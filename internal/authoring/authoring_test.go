package authoring

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/integrio-intropy/intropy-cli/internal/command"
)

func write(t *testing.T, root, name, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func names(f Files) string { return strings.Join(slices.Sorted(maps.Keys(f)), " ") }

func TestReadSendsOnlyContent(t *testing.T) {
	root := t.TempDir()
	if _, err := Read(root); err == nil || !strings.Contains(err.Error(), "intropy message init") {
		t.Errorf("err = %v, want a pointer to message init", err)
	}
	for _, n := range []string{"registry.yaml", "messagegroups/g/m.yaml", "schemagroups/g/s.v1/1.json",
		".env", "secrets.txt", "README.md", "other/x.json", ".git/config", "schemagroups/.DS_Store", "schemagroups/.hidden/x"} {
		write(t, root, n, n)
	}
	files, err := Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := names(files), "messagegroups/g/m.yaml registry.yaml schemagroups/g/s.v1/1.json"; got != want {
		t.Errorf("files = %s, want %s", got, want)
	}
	if err := os.Symlink(filepath.Join(root, "secrets.txt"), filepath.Join(root, "schemagroups", "g", "link.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(root); err == nil || !strings.Contains(err.Error(), "link.json") {
		t.Errorf("err = %v, want the symbolic link refused: it can point at anything", err)
	}
}

// The paths come from a server.
func TestWriteStaysInTheContent(t *testing.T) {
	outside, root := t.TempDir(), t.TempDir()
	write(t, root, "registry.yaml", "x")
	for _, bad := range []string{"../x", "/etc/x", ".git/hooks/pre-commit", "schemagroups/../../x", "schemagroups/.git/config", "Makefile", ""} {
		if _, err := Write(root, Files{"labels.yaml": []byte("x"), bad: []byte("x")}); err == nil {
			t.Errorf("%q was written", bad)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "labels.yaml")); err == nil {
		t.Error("a refused answer was written in part")
	}
	if err := os.Symlink(outside, filepath.Join(root, "schemagroups")); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(root, Files{"schemagroups/x.json": []byte("x")}); err == nil {
		t.Error("wrote through a symbolic link out of the folder")
	}
	got, err := Write(root, Files{"messagegroups/g/m.yaml": []byte("m"), "labels.yaml": []byte("l")})
	if err != nil || strings.Join(got, " ") != "labels.yaml messagegroups/g/m.yaml" {
		t.Errorf("Write = %v, %v", got, err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "messagegroups", "g", "m.yaml")); string(data) != "m" {
		t.Errorf("content = %q", data)
	}
}

func TestInit(t *testing.T) {
	root := filepath.Join(t.TempDir(), "new", "registry")
	for _, bad := range []string{"", "registry.example.com", "ftp://x", "https://x/?q=1"} {
		if _, err := Init(root, "acme", bad, "", ""); err == nil {
			t.Errorf("base URL %q was accepted", bad)
		}
	}
	file, err := Init(root, "acme", "https://registry.example.com/", "Acme: messages", "")
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(file); string(data) != "registryid: acme\nname: 'Acme: messages'\nbaseurl: https://registry.example.com\n" {
		t.Errorf("registry.yaml = %s", data)
	}
	if _, err := Init(root, "other", "https://registry.example.com", "", ""); err == nil {
		t.Error("overwrote a registry")
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestPublishedAt(t *testing.T) {
	repo := t.TempDir()
	root := filepath.Join(repo, "registry")
	published := func(base string) (Files, string, error) {
		return PublishedAt(context.Background(), command.ExecRunner{}, root, base)
	}
	write(t, root, "registry.yaml", "one")
	if f, _, err := published(""); f != nil || err != nil {
		t.Errorf("outside git: %v, %v", f, err)
	}
	git(t, repo, "init", "-q", "-b", "main")
	if f, _, err := published(""); f != nil || err != nil {
		t.Errorf("before the first commit: %v, %v", f, err)
	}
	git(t, repo, "commit", "-q", "--allow-empty", "-m", "empty")
	if f, commit, err := published(""); f == nil || len(f) != 0 || commit == "" || err != nil {
		t.Errorf("before the content: %v, %q, %v", f, commit, err)
	}
	write(t, root, "schemagroups/g/s.v1/1.json", "v1")
	write(t, repo, "outside.txt", "x")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "content")
	git(t, repo, "switch", "-q", "-c", "feature")
	// Published on main after this branch left it: not this branch's to have.
	git(t, repo, "switch", "-q", "main")
	write(t, root, "schemagroups/g/s.v1/2.json", "v2")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "two")
	git(t, repo, "switch", "-q", "feature")
	write(t, root, "schemagroups/g/s.v1/1.json", "edited")

	f, commit, err := published("")
	if err != nil || len(commit) != 40 || names(f) != "registry.yaml schemagroups/g/s.v1/1.json" || string(f["schemagroups/g/s.v1/1.json"]) != "v1" {
		t.Errorf("published = %s at %q, %v", names(f), commit, err)
	}
	if _, _, err := published("no-such-branch"); err == nil {
		t.Error("an unknown base was accepted")
	}
	git(t, repo, "branch", "-m", "main", "trunk")
	if _, _, err := published(""); err == nil || !strings.Contains(err.Error(), "--base") {
		t.Errorf("err = %v, want a pointer to --base", err)
	}
}

func TestClient(t *testing.T) {
	var got Request
	status, answer := 200, `{"files":{"labels.yaml":"eA=="},"version":"/v/1","issues":[{"level":"warning","file":"f","message":"m"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/sub/authoring" || r.Header.Get("User-Agent") != "intropy/test" || r.Header.Get("Authorization") != "Bearer t0ken" {
			t.Errorf("%s %s %q", r.Method, r.URL.Path, r.Header.Get("User-Agent"))
		}
		got = Request{}
		_ = json.NewDecoder(r.Body).Decode(&got)
		if status == 307 {
			w.Header().Set("Location", "/elsewhere")
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c, err := New(srv.URL+"/sub/", "intropy/test", func(context.Context) (string, error) { return "t0ken", nil })
	if err != nil {
		t.Fatal(err)
	}
	do := func() (*Result, error) {
		return c.Do(context.Background(), Request{Operation: OpVersion, Files: Files{"registry.yaml": []byte("r")}, Schema: []byte("s")})
	}
	r, err := do()
	if err != nil || string(r.Files["labels.yaml"]) != "x" || r.Version != "/v/1" || r.Issues[0].IsError() {
		t.Errorf("result = %+v, %v", r, err)
	}
	if got.Operation != "version" || string(got.Files["registry.yaml"]) != "r" || string(got.Schema) != "s" {
		t.Errorf("request = %+v", got)
	}

	status, answer = 422, `{"title":"does not build","reason":"breaking","issues":[{"level":"error","file":"2.json","message":"not compatible"}]}`
	_, err = do()
	var refused *RefusedError
	if !errors.As(err, &refused) || refused.Reason != ReasonBreaking || err.Error() != "does not build\n2.json: not compatible" {
		t.Errorf("err = %v", err)
	}
	for _, status = range []int{404, 405} {
		if _, err = do(); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%d: err = %v, want ErrUnsupported", status, err)
		}
	}
	answer = `{"title":"A bearer token is required."}`
	for _, status = range []int{307, 401, 413, 500} {
		if _, err = do(); err == nil || !strings.Contains(err.Error(), http.StatusText(status)) || !strings.Contains(err.Error(), "bearer token") {
			t.Errorf("%d: err = %v", status, err)
		}
	}
	if _, err := New("registry.example.com", "", nil); err == nil {
		t.Error("a relative URL was accepted")
	}
}
