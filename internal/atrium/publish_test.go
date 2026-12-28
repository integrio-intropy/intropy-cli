package atrium

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/integrio-intropy/intropy-cli/internal/gittest"
	"github.com/integrio-intropy/intropy-cli/internal/template"
	"github.com/integrio-intropy/intropy-cli/internal/topology"
)

const record = `{"apiVersion":"topology.intropy.io/v1","kind":"SystemTopology","system":"order-flow"}`

// workspace builds a pushed system repository: an origin, and a clone holding
// one system host with a README and RUNBOOK at its root.
func workspace(t *testing.T) string {
	t.Helper()
	origin := gittest.NewRepo(t, "main")
	gittest.Commit(t, origin, "RUNBOOK.md", "# Runbook\n", "runbook")
	if err := template.WriteScaffold(filepath.Join(origin, "order-flow", "system-host"),
		template.Scaffold{Role: template.RoleSystemHost, Values: map[string]any{"name": "order-flow"}}); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, origin, "add", ".")
	gittest.Run(t, origin, "commit", "--quiet", "-m", "host")

	clone := t.TempDir()
	gittest.Run(t, clone, "clone", "--quiet", origin, ".")
	gittest.Run(t, clone, "config", "user.email", "test@example.com")
	gittest.Run(t, clone, "config", "user.name", "test")
	// A local path is not a hosted remote; point origin's URL somewhere that
	// names an owner while fetches still go to the local origin.
	gittest.Run(t, clone, "config", "remote.origin.url", "git@github.com:acme/order-flow.git")
	gittest.Run(t, clone, "config", "url."+origin+".insteadOf", "git@github.com:acme/order-flow.git")
	return clone
}

func fakeGraph(t *testing.T) {
	t.Helper()
	prev := runGraphRecord
	runGraphRecord = func(_ context.Context, _ string) (*topology.Topology, []byte, error) {
		topo, err := topology.Decode(strings.NewReader(record))
		return topo, []byte(record), err
	}
	t.Cleanup(func() { runGraphRecord = prev })
}

// atrium is a stand-in ingest endpoint that records what it received.
type atrium struct {
	status int
	reply  string
	got    *ingestRequest
	auth   string
}

func (a *atrium) serve(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/topologies" {
			t.Errorf("got %s %s", r.Method, r.URL.Path)
		}
		a.auth = r.Header.Get("Authorization")
		a.got = &ingestRequest{}
		if err := json.NewDecoder(r.Body).Decode(a.got); err != nil {
			t.Error(err)
		}
		w.WriteHeader(a.status)
		w.Write([]byte(a.reply))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func publish(t *testing.T, dir, url string) (string, error) {
	t.Helper()
	var stderr bytes.Buffer
	err := Publish(context.Background(), Options{SourceDir: dir, URL: url, Token: "secret", Stderr: &stderr})
	return stderr.String(), err
}

func TestPublishPostsTheRecordWithItsCommit(t *testing.T) {
	fakeGraph(t)
	dir := workspace(t)
	a := &atrium{status: http.StatusCreated}
	url := a.serve(t)

	stderr, err := publish(t, dir, url)
	if err != nil {
		t.Fatal(err)
	}
	if a.auth != "Bearer secret" {
		t.Errorf("Authorization = %q", a.auth)
	}
	if a.got.Repository != "acme/order-flow" || a.got.Ref != "refs/heads/main" || a.got.Commit != gittest.HEAD(t, dir) {
		t.Errorf("got repository %q, ref %q, commit %q", a.got.Repository, a.got.Ref, a.got.Commit)
	}
	want := gittest.Run(t, dir, "show", "-s", "--format=%cI", "HEAD")
	if a.got.CommittedAt != strings.TrimSpace(want) {
		t.Errorf("committedAt = %q, want the committer time %q", a.got.CommittedAt, want)
	}
	if string(a.got.Document) != record {
		t.Errorf("document = %s, want the record as the host printed it", a.got.Document)
	}
	// No docs in the system's directory: the repository root's are the system's.
	if got := docSummary(a.got.Docs); got != "README.md:system,RUNBOOK.md:system" {
		t.Errorf("docs = %v", got)
	}
	if !strings.Contains(stderr, "published order-flow @ ") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestPublishAgainWithNewDocsSaysSo(t *testing.T) {
	fakeGraph(t)
	a := &atrium{status: http.StatusOK, reply: `{"system":"order-flow","created":false,"updated":true}`}
	stderr, err := publish(t, workspace(t), a.serve(t))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "updated its topology and docs") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestPublishTwiceIsNotAnError(t *testing.T) {
	fakeGraph(t)
	a := &atrium{status: http.StatusOK}
	stderr, err := publish(t, workspace(t), a.serve(t))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "is already published") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestPublishRefusesUncommittedChanges(t *testing.T) {
	fakeGraph(t)
	dir := workspace(t)
	gittest.WriteFile(t, filepath.Join(dir, "order-flow", "Program.cs"), "// wip\n")
	a := &atrium{status: http.StatusCreated}

	_, err := publish(t, dir, a.serve(t))
	if err == nil || !strings.Contains(err.Error(), "uncommitted changes") {
		t.Fatalf("err = %v", err)
	}
	if a.got != nil {
		t.Error("posted despite uncommitted changes")
	}
}

func TestPublishRefusesACommitNotOnTheDefaultBranch(t *testing.T) {
	fakeGraph(t)
	dir := workspace(t)
	gittest.Run(t, dir, "switch", "--quiet", "-c", "feature")
	gittest.Commit(t, dir, "order-flow/Program.cs", "// feature\n", "feature")
	a := &atrium{status: http.StatusCreated}

	_, err := publish(t, dir, a.serve(t))
	if err == nil || !strings.Contains(err.Error(), "is not on origin/main") {
		t.Fatalf("err = %v", err)
	}
	if a.got != nil {
		t.Error("posted a commit that is not on the default branch")
	}
}

func TestPublishReportsAtriumsReason(t *testing.T) {
	fakeGraph(t)
	a := &atrium{status: http.StatusUnauthorized, reply: `{"error":"a valid bearer token is required"}`}
	_, err := publish(t, workspace(t), a.serve(t))
	if err == nil {
		t.Fatal("want an error")
	}
	for _, want := range []string{"401", "a valid bearer token is required", "INTROPY_ATRIUM_TOKEN"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should mention %q", err, want)
		}
	}
}

func TestPublishNeedsAToken(t *testing.T) {
	err := Publish(context.Background(), Options{URL: "http://atrium.example"})
	if err == nil || !strings.Contains(err.Error(), "INTROPY_ATRIUM_TOKEN") {
		t.Fatalf("err = %v", err)
	}
}

func TestRepositorySlug(t *testing.T) {
	for remote, want := range map[string]string{
		"git@github.com:acme/order-flow.git":       "acme/order-flow",
		"https://github.com/acme/order-flow":       "acme/order-flow",
		"https://github.com/acme/order-flow.git/":  "acme/order-flow",
		"ssh://git@github.com/acme/order-flow.git": "acme/order-flow",
	} {
		got, err := RepositorySlug(remote)
		if err != nil || got != want {
			t.Errorf("RepositorySlug(%q) = %q, %v; want %q", remote, got, err, want)
		}
	}
	if _, err := RepositorySlug("order-flow"); err == nil {
		t.Error("want an error for a remote without an owner")
	}
}

// docSummary is path:about[:component] per doc, in the order sent.
func docSummary(docs []doc) string {
	var out []string
	for _, d := range docs {
		s := d.Path + ":" + d.About
		if d.Component != "" {
			s += ":" + d.Component
		}
		out = append(out, s)
	}
	return strings.Join(out, ",")
}

func TestPublishSendsTheSystemsAndComponentsDocs(t *testing.T) {
	prev := runGraphRecord
	const withComponents = `{"apiVersion":"topology.intropy.io/v1","kind":"SystemTopology","system":"order-flow",
		"components":[{"name":"order-loader","kind":"loader"},{"name":"order-extractor","kind":"extractor"}]}`
	runGraphRecord = func(_ context.Context, _ string) (*topology.Topology, []byte, error) {
		topo, err := topology.Decode(strings.NewReader(withComponents))
		return topo, []byte(withComponents), err
	}
	t.Cleanup(func() { runGraphRecord = prev })

	dir := workspace(t)
	// The system's own README beside its host wins over the root's; its
	// runbook still comes from the root. order-loader has both, the extractor none.
	gittest.WriteFile(t, filepath.Join(dir, "order-flow", "README.md"), "# Order flow\n")
	gittest.WriteFile(t, filepath.Join(dir, "order-flow", "order-loader", "README.md"), "# Loader\n")
	gittest.WriteFile(t, filepath.Join(dir, "order-flow", "order-loader", "RUNBOOK.md"), "# Loader runbook\n")
	gittest.Run(t, dir, "add", ".")
	gittest.Run(t, dir, "commit", "--quiet", "-m", "docs")
	gittest.Run(t, dir, "push", "--quiet", "origin", "HEAD:main")

	a := &atrium{status: http.StatusCreated}
	if _, err := publish(t, dir, a.serve(t)); err != nil {
		t.Fatal(err)
	}
	want := "order-flow/README.md:system,RUNBOOK.md:system," +
		"order-flow/order-loader/README.md:component:order-loader,order-flow/order-loader/RUNBOOK.md:component:order-loader"
	if got := docSummary(a.got.Docs); got != want {
		t.Errorf("docs = %s\nwant   %s", got, want)
	}
	if a.got.Docs[0].Content != "# Order flow\n" {
		t.Errorf("system README = %q", a.got.Docs[0].Content)
	}
}

func TestPublishOfAnOlderCommitSaysANewerOneIsShown(t *testing.T) {
	fakeGraph(t)
	a := &atrium{status: http.StatusCreated, reply: `{"system":"order-flow","created":true,"current":false}`}
	stderr, err := publish(t, workspace(t), a.serve(t))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "stored, but a newer commit of order-flow is shown") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestPublishOfTheShownCommitSaysNothingMore(t *testing.T) {
	fakeGraph(t)
	a := &atrium{status: http.StatusCreated, reply: `{"system":"order-flow","created":true,"current":true}`}
	stderr, err := publish(t, workspace(t), a.serve(t))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stderr, "newer commit") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestPublishIgnoredByAtriumIsReported(t *testing.T) {
	fakeGraph(t)
	a := &atrium{status: http.StatusAccepted, reply: `{"ignored":"only refs/heads/main is stored"}`}
	stderr, err := publish(t, workspace(t), a.serve(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"was not stored", "refs/heads/main is ignored", "only refs/heads/main is stored"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr %q should mention %q", stderr, want)
		}
	}
	if strings.Contains(stderr, "published order-flow") {
		t.Errorf("stderr = %q claims a publish", stderr)
	}
}

func TestPublishReportsANameClash(t *testing.T) {
	fakeGraph(t)
	a := &atrium{status: http.StatusConflict, reply: `{"error":"component order-loader belongs to system billing"}`}
	_, err := publish(t, workspace(t), a.serve(t))
	if err == nil {
		t.Fatal("want an error")
	}
	for _, want := range []string{"409", "component order-loader belongs to system billing", "rename"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should mention %q", err, want)
		}
	}
}
