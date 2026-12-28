// Package config reads the user-level intropy configuration file — settings
// that belong to a person and a machine rather than to a project, such as
// which GitOps repository to deploy through.
//
// Project-scoped state lives elsewhere and is found by walking up from the
// working directory (.intropy/scaffold.json); this package is
// only for the single per-user file.
//
// Precedence is flag > environment > active context > top-level keys. The
// top-level keys are defaults that the active context overrides; a file with
// no contexts behaves exactly as one written before contexts existed. The
// file is optional: a missing one yields the zero Config, because a user who
// passes every setting on the command line should never be told to create a
// config file. A file that exists but cannot be parsed is an error —
// silently ignoring it would mean a typo'd key looks exactly like a setting
// that was never set.
package config

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	// EnvGitopsRepo overrides gitopsRepo. Settings this CLI owns are
	// namespaced with INTROPY_ so they cannot collide with other tools.
	EnvGitopsRepo = "INTROPY_GITOPS_REPO"

	// EnvArgocdServer and EnvArgocdAuthToken are deliberately *not*
	// namespaced: they are the argocd CLI's own variables, and reading them
	// means an existing Argo setup works here with no extra configuration.
	// Borrowed, not ours — do not rename them.
	EnvArgocdServer    = "ARGOCD_SERVER"
	EnvArgocdAuthToken = "ARGOCD_AUTH_TOKEN"

	// EnvTemplateRepo overrides templateRepo. The value is the template
	// library as owner/repo on GitHub.
	EnvTemplateRepo = "INTROPY_TEMPLATE_REPO"

	// EnvRegistryURL overrides registryUrl: the base URL of the read-only
	// xRegistry service that backs the message noun and --subscribes.
	EnvRegistryURL = "INTROPY_REGISTRY_URL"

	// EnvRegistryPath overrides registryPath. A relative value is resolved
	// against the working directory, like any path on the command line.
	EnvRegistryPath = "INTROPY_REGISTRY_PATH"

	// EnvAtriumURL overrides atriumUrl: the base URL of the customer's Atrium
	// portal, which sys publish posts topologies to.
	EnvAtriumURL = "INTROPY_ATRIUM_URL"

	// EnvAtriumToken is Atrium's ingest token. It has no config key on
	// purpose: a secret in a file that is copied between machines and pasted
	// into issues ends up where it should not.
	EnvAtriumToken = "INTROPY_ATRIUM_TOKEN"

	dirName  = "intropy"
	fileName = "config.yaml"
)

// Config is the on-disk file. Fields are optional; every one of them can also
// be supplied by flag or environment variable.
type Config struct {
	// Organization names the customer or organisation the settings belong to.
	// It has no consumer in this package; commands read the resolved value.
	Organization string `yaml:"organization"`

	// GitopsRepo is the clone URL of the GitOps repository that holds the
	// deployment overlays.
	GitopsRepo string `yaml:"gitopsRepo"`

	// ArgocdServer is a fallback for repositories whose deploy.yaml does not
	// name an ArgoCD server. deploy.yaml wins when both are present, since it
	// travels with the repository the overlays live in.
	ArgocdServer string `yaml:"argocdServer"`

	// TemplateRepo is the template library to scaffold from, as owner/repo on
	// GitHub. Empty targets the official library.
	TemplateRepo string `yaml:"templateRepo"`

	// RegistryURL is the base URL of the read-only xRegistry service that
	// backs message discovery and --subscribes resolution. Empty means
	// unconfigured: there is no built-in default, and every consumer must
	// treat the zero value as "nothing to contact".
	RegistryURL string `yaml:"registryUrl"`

	// RegistryPath is a working tree of the registry's content: the folder
	// that holds registry.yaml. The message authoring commands write there,
	// and it is read as the registry when no RegistryURL is set. A relative
	// value in the file is relative to the file's folder; Load makes it
	// absolute.
	RegistryPath string `yaml:"registryPath"`

	// AtriumURL is the base URL of the customer's Atrium portal. Like
	// RegistryURL it has no default: publishing to a guessed host would send
	// one customer's topology to another.
	AtriumURL string `yaml:"atriumUrl"`

	// CurrentContext selects which entry of Contexts is active. It must name
	// a key of Contexts; a dangling pointer is a load error, because
	// resolving against the wrong customer is worse than refusing to run.
	CurrentContext string `yaml:"currentContext"`

	// Contexts bundles the settings that change together when the user
	// changes customer. A context overrides only the top-level keys it sets;
	// the rest fall through to the file's defaults.
	Contexts map[string]Context `yaml:"contexts"`
}

// Context is one named bundle of customer-scoped settings. Every field is
// optional; an unset field falls through to the file's top-level default.
type Context struct {
	Organization string `yaml:"organization"`
	GitopsRepo   string `yaml:"gitopsRepo"`
	ArgocdServer string `yaml:"argocdServer"`
	TemplateRepo string `yaml:"templateRepo"`
	RegistryURL  string `yaml:"registryUrl"`
	RegistryPath string `yaml:"registryPath"`
	AtriumURL    string `yaml:"atriumUrl"`
}

// Flags carries the command-line values that take precedence over everything
// else. Empty fields fall through to the environment and then the file.
type Flags struct {
	Organization string
	GitopsRepo   string
	ArgocdServer string
	TemplateRepo string
	RegistryURL  string
	RegistryPath string
	AtriumURL    string
}

// Dir returns the directory holding the configuration file. It honours
// XDG_CONFIG_HOME and otherwise uses ~/.config on every platform — matching
// argocd and gh rather than os.UserConfigDir, which on macOS would resolve to
// ~/Library/Application Support and put this file somewhere no one would look
// for it.
func Dir() (string, error) {
	if base := os.Getenv("XDG_CONFIG_HOME"); base != "" {
		return filepath.Join(base, dirName), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home directory: %w", err)
	}
	return filepath.Join(home, ".config", dirName), nil
}

// Path returns the full path of the configuration file, whether or not it
// exists. Use it in error messages so users know which file to create.
func Path() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, fileName), nil
}

// Load reads the configuration file. A missing file yields the zero Config
// and no error; anything else — unreadable, malformed, or carrying unknown
// keys — is an error naming the path.
func Load() (Config, error) {
	path, err := Path()
	if err != nil {
		return Config{}, err
	}
	return loadFile(path)
}

func loadFile(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Config{}, nil
		}
		return Config{}, fmt.Errorf("read %s: %w", path, err)
	}
	defer f.Close()

	var cfg Config
	dec := yaml.NewDecoder(f)
	// Reject unknown keys: a misspelled setting that is silently dropped is
	// indistinguishable from one that was never set, and produces a confusing
	// failure much further along.
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		if errors.Is(err, io.EOF) {
			// An empty file is a legitimate way to say "no settings".
			return Config{}, nil
		}
		return Config{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := cfg.validateCurrentContext(path); err != nil {
		return Config{}, err
	}
	dir := filepath.Dir(path)
	cfg.RegistryPath = resolveFrom(dir, cfg.RegistryPath)
	for name, ctx := range cfg.Contexts {
		ctx.RegistryPath = resolveFrom(dir, ctx.RegistryPath)
		cfg.Contexts[name] = ctx
	}
	return cfg, nil
}

// resolveFrom resolves a path written in a file in dir. Empty stays empty:
// it means unset.
func resolveFrom(dir, path string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dir, path)
}

// validateCurrentContext rejects a currentContext that names no entry of
// Contexts. The check runs at load so every command reports it, not just the
// ones that happen to read a context-backed setting.
func (c Config) validateCurrentContext(path string) error {
	if c.CurrentContext == "" {
		return nil
	}
	if _, ok := c.Contexts[c.CurrentContext]; ok {
		return nil
	}
	return UnknownContextError(path, c.CurrentContext, c.Contexts)
}

// UnknownContextError builds the message shared by load-time validation and
// 'context use': one builder so the two texts cannot drift. The format
// follows the house error voice — what failed on the first line, the valid
// values on the second.
func UnknownContextError(path, name string, contexts map[string]Context) error {
	if len(contexts) == 0 {
		return fmt.Errorf("currentContext %q does not exist in %s\nno contexts configured in %s", name, path, path)
	}
	names := make([]string, 0, len(contexts))
	for n := range contexts {
		names = append(names, n)
	}
	sort.Strings(names)
	return fmt.Errorf("currentContext %q does not exist in %s\nvalid contexts: %s", name, path, strings.Join(names, ", "))
}

// Resolve layers flag values over the environment, the active context, and
// then the file's top-level defaults. The result is what the command should
// actually use.
func (c Config) Resolve(flags Flags) Config {
	ctx := c.Contexts[c.CurrentContext]
	return Config{
		// Organization has no environment variable: it travels with the
		// customer, so it lives in contexts and flags only.
		Organization: cmp.Or(flags.Organization, ctx.Organization, c.Organization),
		GitopsRepo:   cmp.Or(flags.GitopsRepo, os.Getenv(EnvGitopsRepo), ctx.GitopsRepo, c.GitopsRepo),
		ArgocdServer: cmp.Or(flags.ArgocdServer, os.Getenv(EnvArgocdServer), ctx.ArgocdServer, c.ArgocdServer),
		TemplateRepo: cmp.Or(flags.TemplateRepo, os.Getenv(EnvTemplateRepo), ctx.TemplateRepo, c.TemplateRepo),
		RegistryURL:  cmp.Or(flags.RegistryURL, os.Getenv(EnvRegistryURL), ctx.RegistryURL, c.RegistryURL),
		RegistryPath: cmp.Or(flags.RegistryPath, os.Getenv(EnvRegistryPath), ctx.RegistryPath, c.RegistryPath),
		AtriumURL:    cmp.Or(flags.AtriumURL, os.Getenv(EnvAtriumURL), ctx.AtriumURL, c.AtriumURL),
		// The resolved config answers "what am I pointed at"; the selection
		// itself is not re-layered, so both travel through unchanged.
		CurrentContext: c.CurrentContext,
		Contexts:       c.Contexts,
	}
}

// SetCurrentContext points the file at path at the named context, changing
// nothing else. The write is a line-level text edit rather than a YAML
// round-trip because the file is the user's: comments and key order must
// survive. The file is re-parsed before editing so a write never lands on
// contents this package would refuse to read, and the replacement goes
// through a temporary file plus rename so a crash cannot leave the file
// half-written. The file must already exist and contain the named context —
// switching to a context that is not there is a caller error, not something
// to fix by creating files.
func SetCurrentContext(path, name string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("no contexts configured in %s", path)
		}
		return fmt.Errorf("read %s: %w", path, err)
	}
	cfg, err := loadFile(path)
	if err != nil {
		return err
	}
	if _, ok := cfg.Contexts[name]; !ok {
		return UnknownContextError(path, name, cfg.Contexts)
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}

	edited := replaceCurrentContextLine(string(raw), name)

	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(edited); err != nil {
		tmp.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := tmp.Chmod(info.Mode()); err != nil {
		tmp.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// currentContextLine matches a top-level currentContext mapping. The
// column-0 anchor is load-bearing: the key is only meaningful at top level,
// so an indented look-alike nested under another key must not match.
var currentContextLine = regexp.MustCompile(`(?m)^currentContext:[^\n]*`)

// replaceCurrentContextLine swaps the value of the top-level currentContext
// key, preserving any trailing comment, or appends the key when the file
// lacks one. Appending is the only always-safe anchor: inserting before the
// contexts key would detach any comment block written directly above it.
func replaceCurrentContextLine(text, name string) string {
	replacement := "currentContext: " + name
	if loc := currentContextLine.FindStringIndex(text); loc != nil {
		line := text[loc[0]:loc[1]]
		if i := strings.Index(line, "#"); i >= 0 {
			replacement += " " + strings.TrimLeft(line[i:], " \t")
		}
		return text[:loc[0]] + replacement + text[loc[1]:]
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text + replacement + "\n"
}

// RequireGitopsRepo returns the resolved GitOps repository URL, or an error
// listing every way it can be supplied.
func (c Config) RequireGitopsRepo() (string, error) {
	if c.GitopsRepo != "" {
		return c.GitopsRepo, nil
	}
	path, err := Path()
	if err != nil {
		path = filepath.Join("~", ".config", dirName, fileName)
	}
	return "", fmt.Errorf("no GitOps repository configured; pass --gitops-repo, set %s, or add gitopsRepo to %s", EnvGitopsRepo, path)
}

// RequireRegistryURL returns the resolved xRegistry base URL, or an error
// listing every way it can be supplied. An empty value is unconfigured, not
// a default: no consumer may guess a registry host on the user's behalf.
func (c Config) RequireRegistryURL() (string, error) {
	if c.RegistryURL != "" {
		return c.RegistryURL, nil
	}
	path, err := Path()
	if err != nil {
		path = filepath.Join("~", ".config", dirName, fileName)
	}
	return "", fmt.Errorf("no xRegistry configured; pass --registry-url, set %s, or add registryUrl to %s", EnvRegistryURL, path)
}

// RequireRegistryPath returns the resolved working tree of the registry's
// content, or an error listing every way it can be supplied.
func (c Config) RequireRegistryPath() (string, error) {
	if c.RegistryPath != "" {
		return c.RegistryPath, nil
	}
	path, err := Path()
	if err != nil {
		path = filepath.Join("~", ".config", dirName, fileName)
	}
	return "", fmt.Errorf("no registry content folder configured; pass --registry-path, set %s, or add registryPath to %s", EnvRegistryPath, path)
}

// ParseTemplateRepo splits a templateRepo value into owner and repo. An empty
// value is valid and yields empty results, meaning the official library. The
// value must be exactly owner/repo: URLs and SSH remotes are rejected here
// rather than failing later as a confusing 404 from the GitHub API, and the
// library is fetched over the GitHub API, so nothing but GitHub can serve it.
func ParseTemplateRepo(s string) (owner, repo string, err error) {
	if s == "" {
		return "", "", nil
	}
	if strings.ContainsAny(s, ":@") || strings.Contains(s, "://") {
		return "", "", fmt.Errorf("template repository %q is not owner/repo — the template library is fetched from GitHub, so configure it as owner/repo (e.g. acme/intropy-templates)", s)
	}
	parts := strings.Split(s, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("template repository %q is not owner/repo (e.g. acme/intropy-templates)", s)
	}
	return parts[0], parts[1], nil
}

// RequireAtriumURL returns the resolved Atrium base URL, or an error listing
// every way it can be supplied.
func (c Config) RequireAtriumURL() (string, error) {
	if c.AtriumURL != "" {
		return c.AtriumURL, nil
	}
	path, err := Path()
	if err != nil {
		path = filepath.Join("~", ".config", dirName, fileName)
	}
	return "", fmt.Errorf("no Atrium URL configured; pass --atrium-url, set %s, or add atriumUrl to %s", EnvAtriumURL, path)
}
