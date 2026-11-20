// Package atrium publishes a system's topology to Atrium, the customer's
// integration portal.
//
// Atrium shares no code with the CLI: the contract is its ingest endpoint and
// the topology record the system host's graph verb prints. The record is sent
// as the host printed it, so Atrium can read fields this CLI does not model.
package atrium

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/integrio-intropy/intropy-cli/internal/command"
	"github.com/integrio-intropy/intropy-cli/internal/config"
	"github.com/integrio-intropy/intropy-cli/internal/deploy"
	"github.com/integrio-intropy/intropy-cli/internal/git"
	"github.com/integrio-intropy/intropy-cli/internal/gitops"
	"github.com/integrio-intropy/intropy-cli/internal/template"
	"github.com/integrio-intropy/intropy-cli/internal/topology"
)

// docFiles are the files Atrium shows beside a system, and beside each of
// its components.
var docFiles = []string{"README.md", "RUNBOOK.md"}

// What a doc describes, as Atrium's ingest names it.
const (
	aboutSystem    = "system"
	aboutComponent = "component"
)

// requestTimeout bounds the ingest call. A topology is kilobytes; anything
// slower than this is a portal that is down, not one that is busy.
const requestTimeout = 30 * time.Second

// runGraphRecord is a seam so tests need no .NET SDK.
var runGraphRecord = topology.RunGraphRecord

// Options configures Publish.
type Options struct {
	// System selects the host when the workspace holds several.
	System string

	// SourceDir is the workspace to search for system hosts; defaults to the
	// working directory.
	SourceDir string

	// URL is Atrium's base URL and Token its ingest token.
	URL   string
	Token string

	Runner     command.Runner
	HTTPClient *http.Client
	UserAgent  string
	Stderr     io.Writer
}

// ingestRequest is the body of Atrium's POST /api/topologies.
type ingestRequest struct {
	Repository string `json:"repository"`
	Commit     string `json:"commit"`
	Ref        string `json:"ref"`
	// CommittedAt is the commit's committer time in RFC 3339. Atrium orders a
	// system's snapshots by it, so a publish that arrives late does not
	// replace a newer commit's topology.
	CommittedAt string          `json:"committedAt,omitempty"`
	Document    json.RawMessage `json:"document"`
	Docs        []doc           `json:"docs,omitempty"`
}

type doc struct {
	// Path is relative to the repository's root, with forward slashes.
	Path    string `json:"path"`
	Content string `json:"content"`
	// About is aboutSystem, or aboutComponent with Component naming it.
	About     string `json:"about"`
	Component string `json:"component,omitempty"`
}

// Publish reads one system's topology and posts it to Atrium.
//
// Only a commit on the remote's default branch is published, with the
// system's directory clean. Atrium shows the snapshot of the newest commit it
// holds, by the committer time sent with it, so a branch or a dirty tree would
// replace what the default branch declares.
func Publish(ctx context.Context, opts Options) error {
	if opts.Token == "" {
		return fmt.Errorf("no Atrium ingest token; set %s", config.EnvAtriumToken)
	}
	if opts.SourceDir == "" {
		opts.SourceDir = "."
	}
	if opts.Runner == nil {
		opts.Runner = git.DefaultRunner()
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: requestTimeout}
	}

	hosts, warnings := template.ListSystemHosts(opts.SourceDir)
	for _, w := range warnings {
		fmt.Fprintf(opts.Stderr, "warning: %v\n", w)
	}
	host, err := deploy.SelectHost(hosts, opts.System, opts.SourceDir)
	if err != nil {
		return err
	}

	// The system directory, not the host: the components the topology
	// describes are the host's siblings.
	g := git.Client{Runner: opts.Runner, Dir: filepath.Dir(host.Path)}
	src, err := inspectSource(ctx, g)
	if err != nil {
		return err
	}

	fmt.Fprintf(opts.Stderr, "reading topology from %s (building first; this can take a minute)\n", host.Path)
	topo, record, err := runGraphRecord(ctx, host.Path)
	if err != nil {
		return fmt.Errorf("%s: %w", host.Path, err)
	}
	if opts.System != "" && topo.System != opts.System {
		fmt.Fprintf(opts.Stderr, "warning: the topology declares system %q, not %q\n", topo.System, opts.System)
	}

	components := make([]string, 0, len(topo.Components))
	for _, c := range topo.Components {
		components = append(components, c.Name)
	}
	docs, err := readDocs(src.root, filepath.Dir(host.Path), components)
	if err != nil {
		return err
	}

	ref := "refs/heads/" + src.branch
	out, err := post(ctx, opts, ingestRequest{
		Repository:  src.repository,
		Commit:      src.commit,
		Ref:         ref,
		CommittedAt: src.committedAt.Format(time.RFC3339),
		Document:    record,
		Docs:        docs,
	})
	if err != nil {
		return err
	}
	target := opts.URL
	if u, err := url.Parse(opts.URL); err == nil && u.Host != "" {
		target = u.Host
	}
	at := fmt.Sprintf("%s @ %s", topo.System, git.ShortSHA(src.commit))
	switch out.saved {
	case savedIgnored:
		reason := out.reason
		if reason == "" {
			reason = "Atrium stores only the main branch"
		}
		fmt.Fprintf(opts.Stderr, "%s was not stored by %s: %s is ignored (%s)\n", at, target, ref, reason)
		return nil
	case savedCreated:
		fmt.Fprintf(opts.Stderr, "published %s to %s\n", at, target)
	case savedUpdated:
		fmt.Fprintf(opts.Stderr, "%s was already published to %s; updated its topology and docs\n", at, target)
	default:
		fmt.Fprintf(opts.Stderr, "%s is already published to %s\n", at, target)
	}
	if !out.current {
		fmt.Fprintf(opts.Stderr, "stored, but a newer commit of %s is shown\n", topo.System)
	}
	return nil
}

// What Atrium did with a snapshot.
type saved int

const (
	savedCreated saved = iota
	// savedUpdated: a commit Atrium had, now with a different topology or
	// docs, as when this CLI reads more files than the one that published it.
	savedUpdated
	savedUnchanged
	// savedIgnored: Atrium accepted the request but stored nothing, as for a
	// ref other than the one it shows.
	savedIgnored
)

// outcome is what Atrium replied to a publish.
type outcome struct {
	saved saved
	// current is whether the snapshot is the one Atrium shows for the system.
	// A snapshot of an older commit than Atrium holds is stored but not shown.
	// True when Atrium does not say, as an Atrium that orders by arrival.
	current bool
	// reason is why a snapshot was ignored, when Atrium says.
	reason string
}

// sourceState is what the system's repository says about the commit to publish.
type sourceState struct {
	root        string
	repository  string
	commit      string
	committedAt time.Time
	branch      string
}

func inspectSource(ctx context.Context, g git.Client) (sourceState, error) {
	var st sourceState
	var err error
	if st.root, err = g.TopLevel(ctx); err != nil {
		return st, err
	}
	dirty, err := g.Status(ctx, ".")
	if err != nil {
		return st, err
	}
	if len(dirty) > 0 {
		return st, fmt.Errorf("uncommitted changes in %s:\n  %s\ncommit and push them first, so the topology matches its commit",
			g.Dir, strings.Join(dirty, "\n  "))
	}
	if st.commit, err = g.HEAD(ctx); err != nil {
		return st, err
	}
	if st.committedAt, err = g.CommitTime(ctx, st.commit); err != nil {
		return st, err
	}

	remoteURL, ok, err := g.RemoteURL(ctx, gitops.RemoteName)
	if err != nil {
		return st, err
	}
	if !ok {
		return st, fmt.Errorf("the repository has no %s remote; Atrium identifies a system's repository by it", gitops.RemoteName)
	}
	if st.repository, err = RepositorySlug(remoteURL); err != nil {
		return st, err
	}

	if st.branch, err = g.DefaultBranch(ctx, gitops.RemoteName); err != nil {
		return st, err
	}
	// Fetch first: a stale remote-tracking ref makes a pushed commit look unpushed.
	if err := g.Fetch(ctx, gitops.RemoteName, st.branch); err != nil {
		return st, err
	}
	remoteRef := gitops.RemoteName + "/" + st.branch
	onDefault, err := g.IsAncestor(ctx, st.commit, remoteRef)
	if err != nil {
		return st, err
	}
	if !onDefault {
		return st, fmt.Errorf("HEAD (%s) is not on %s\nAtrium shows the default branch; publish from a pushed commit on %s",
			git.ShortSHA(st.commit), remoteRef, st.branch)
	}
	return st, nil
}

// RepositorySlug reduces a git remote URL to owner/name, the form Atrium
// identifies a repository by. It accepts https, ssh and scp-style URLs.
func RepositorySlug(remote string) (string, error) {
	p := remote
	if strings.Contains(remote, "://") {
		u, err := url.Parse(remote)
		if err != nil {
			return "", fmt.Errorf("read remote URL %s: %w", remote, err)
		}
		p = u.Path
	} else if _, after, ok := strings.Cut(remote, ":"); ok {
		p = after
	}
	p = strings.TrimSuffix(strings.Trim(p, "/"), ".git")
	owner, name := path.Split(p)
	owner = path.Base(strings.TrimSuffix(owner, "/"))
	if name == "" || owner == "" || owner == "." || owner == "/" {
		return "", fmt.Errorf("remote URL %s does not name an owner and a repository", remote)
	}
	return owner + "/" + name, nil
}

// readDocs reads the README.md and RUNBOOK.md Atrium shows. The system's come
// from its directory (the host's parent), or the repository's root when the
// system has none there, so two systems in one repository each get their
// own. A component's come from its directory, the host's sibling named after
// it. Paths are sent relative to the root, so Atrium can link to the files.
func readDocs(root, systemDir string, components []string) ([]doc, error) {
	root, err := realPath(root)
	if err != nil {
		return nil, err
	}
	if systemDir, err = realPath(systemDir); err != nil {
		return nil, err
	}
	var docs []doc
	add := func(file, about, component string) (bool, error) {
		b, err := os.ReadFile(file)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("read %s: %w", file, err)
		}
		rel, err := filepath.Rel(root, file)
		if err != nil {
			return false, err
		}
		docs = append(docs, doc{Path: filepath.ToSlash(rel), Content: string(b), About: about, Component: component})
		return true, nil
	}
	for _, name := range docFiles {
		for _, dir := range []string{systemDir, root} {
			found, err := add(filepath.Join(dir, name), aboutSystem, "")
			if err != nil {
				return nil, err
			}
			if found {
				break
			}
		}
	}
	for _, c := range components {
		for _, name := range docFiles {
			if _, err := add(filepath.Join(systemDir, c, name), aboutComponent, c); err != nil {
				return nil, err
			}
		}
	}
	return docs, nil
}

// realPath is an absolute path with symlinks resolved, so paths under the
// git root (which git reports resolved) can be made relative to it.
func realPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// post sends the snapshot and reports what Atrium did with it. A snapshot
// Atrium already holds for the same system and commit is not an error:
// publishing twice is how a missed publish is retried, and how docs this CLI
// reads that an older one didn't reach Atrium.
func post(ctx context.Context, opts Options, body ingestRequest) (outcome, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return outcome{}, err
	}
	endpoint := strings.TrimRight(opts.URL, "/") + "/api/topologies"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return outcome{}, fmt.Errorf("publish to %s: %w", opts.URL, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+opts.Token)
	if opts.UserAgent != "" {
		req.Header.Set("User-Agent", opts.UserAgent)
	}
	res, err := opts.HTTPClient.Do(req)
	if err != nil {
		return outcome{}, fmt.Errorf("publish to %s: %w", opts.URL, err)
	}
	defer res.Body.Close()

	reply, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	var r struct {
		Updated bool  `json:"updated"`
		Current *bool `json:"current"`
		// Ignored is true, or the reason as a string.
		Ignored json.RawMessage `json:"ignored"`
		Reason  string          `json:"reason"`
		Message string          `json:"message"`
		Error   string          `json:"error"`
	}
	parsed := json.Unmarshal(reply, &r) == nil
	out := outcome{current: !parsed || r.Current == nil || *r.Current}

	switch res.StatusCode {
	case http.StatusCreated:
		out.saved = savedCreated
		return out, nil
	case http.StatusOK:
		out.saved = savedUnchanged
		if r.Updated {
			out.saved = savedUpdated
		}
		return out, nil
	case http.StatusAccepted:
		out.saved = savedIgnored
		var reason string
		if json.Unmarshal(r.Ignored, &reason) != nil {
			reason = ""
		}
		out.reason = firstNonEmpty(reason, r.Reason, r.Message)
		return out, nil
	}
	msg := strings.TrimSpace(string(reply))
	if parsed && r.Error != "" {
		msg = r.Error
	}
	err = fmt.Errorf("atrium refused the topology: %s: %s", res.Status, msg)
	switch res.StatusCode {
	case http.StatusUnauthorized:
		err = fmt.Errorf("%w\ncheck %s", err, config.EnvAtriumToken)
	case http.StatusConflict:
		err = fmt.Errorf("%w\ncomponent and message names are unique across the systems Atrium shows; rename the one that clashes", err)
	}
	return outcome{}, err
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}
