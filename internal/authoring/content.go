package authoring

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/integrio-intropy/intropy-cli/internal/command"
	"gopkg.in/yaml.v3"
)

// registryFile marks a content folder: every registry has one.
const registryFile = "registry.yaml"

// entries are what a content folder holds. Only these are sent: a folder may
// hold other files, and those are not the registry's business.
var entries = []string{registryFile, "labels.yaml", "messagegroups", "schemagroups", "apigroups"}

// Require refuses a folder that holds no registry.
func Require(root string) error {
	_, err := os.Stat(filepath.Join(root, registryFile))
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s holds no %s\nrun 'intropy message init <registry-id>' to start a registry there", root, registryFile)
	}
	return err
}

// Read reads the content under root. Dot files are left out: editors and
// operating systems leave them, and the format has none.
func Read(root string) (Files, error) {
	if err := Require(root); err != nil {
		return nil, err
	}
	files := Files{}
	for _, entry := range entries {
		err := filepath.WalkDir(filepath.Join(root, entry), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if strings.HasPrefix(d.Name(), ".") {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if !d.Type().IsRegular() {
				return fmt.Errorf("%s is not a regular file", p)
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			files[filepath.ToSlash(rel)] = data
			return nil
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("read %s: %w", root, err)
		}
	}
	return files, nil
}

// Write writes files under root and returns their paths, sorted. The paths
// come from a server, so each must be one Read would have sent, and none
// may leave root, through a symbolic link either.
func Write(root string, files Files) ([]string, error) {
	names := slices.Sorted(maps.Keys(files))
	for _, name := range names {
		if !isContent(name) {
			return nil, fmt.Errorf("the registry answered with a file outside its content: %q", name)
		}
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	for _, name := range names {
		file := filepath.FromSlash(name)
		if err := dir.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return nil, err
		}
		if err := dir.WriteFile(file, files[name], 0o644); err != nil {
			return nil, err
		}
	}
	return names, nil
}

func isContent(name string) bool {
	parts := strings.Split(name, "/")
	return name == path.Clean(name) && filepath.IsLocal(filepath.FromSlash(name)) &&
		slices.Contains(entries, parts[0]) &&
		!slices.ContainsFunc(parts, func(p string) bool { return strings.HasPrefix(p, ".") })
}

// Init writes registry.yaml into root, creating the folder when it is
// missing. It is the one file written without the registry's help: a
// registry cannot run before it exists.
func Init(root, id, baseURL, name, description string) (string, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("base URL %q is not an http(s) URL such as https://registry.example.com", baseURL)
	}
	doc, err := yaml.Marshal(struct {
		RegistryID  string `yaml:"registryid"`
		Name        string `yaml:"name,omitempty"`
		Description string `yaml:"description,omitempty"`
		BaseURL     string `yaml:"baseurl"`
	}{id, name, description, strings.TrimSuffix(baseURL, "/")})
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	file := filepath.Join(root, registryFile)
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("%s already holds a registry", root)
	}
	if err != nil {
		return "", err
	}
	_, err = f.Write(doc)
	return file, errors.Join(err, f.Close())
}

// PublishedAt reads the content as it is at the merge base of base and HEAD,
// and the commit. That is the published content the working tree started
// from: a version published since is not one this tree removed. Empty base
// finds the main branch. Nil files mean nothing can have been published: the
// folder is in no git repository, or the repository has no commit.
func PublishedAt(ctx context.Context, git command.Runner, root, base string) (Files, string, error) {
	run := func(args ...string) (string, error) {
		out, _, err := git.Run(ctx, root, "git", args...)
		return string(out), err
	}
	if _, err := run("rev-parse", "--show-toplevel"); err != nil {
		var exit *command.ExitError
		if errors.As(err, &exit) && strings.Contains(exit.Stderr, "not a git repository") {
			return nil, "", nil
		}
		return nil, "", err
	}
	exists := func(ref string) bool {
		_, err := run("rev-parse", "--verify", "--quiet", ref+"^{commit}")
		return err == nil
	}
	if !exists("HEAD") {
		return nil, "", ctx.Err()
	}
	if base == "" {
		candidates := []string{"origin/HEAD", "origin/main", "origin/master", "main", "master"}
		i := slices.IndexFunc(candidates, exists)
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		if i < 0 {
			return nil, "", errors.New("no main branch to compare the published versions with\nname the branch or commit with --base")
		}
		base = candidates[i]
	}
	out, err := run("merge-base", base, "HEAD")
	if err != nil {
		return nil, "", fmt.Errorf("find where this branch left %s: %w", base, err)
	}
	commit := strings.TrimSpace(out)
	files := Files{}
	// Run in root, both commands see only root and name files relative to it;
	// archive fails when the commit has nothing there.
	if out, err = run("ls-tree", "-r", "--name-only", commit); err != nil || out == "" {
		return files, commit, err
	}
	archive, err := run("archive", "--format=tar", commit)
	if err != nil {
		return nil, "", err
	}
	r := tar.NewReader(bytes.NewReader([]byte(archive)))
	for {
		h, err := r.Next()
		if err == io.EOF {
			return files, commit, nil
		}
		if err != nil {
			return nil, "", fmt.Errorf("read the content at %s: %w", commit, err)
		}
		if h.Typeflag != tar.TypeReg || !isContent(h.Name) {
			continue
		}
		if files[h.Name], err = io.ReadAll(r); err != nil {
			return nil, "", fmt.Errorf("read the content at %s: %w", commit, err)
		}
	}
}
