package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/integrio-intropy/intropy-cli/internal/authoring"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// stubAuthoring is a registry's authoring endpoint that answers what a test
// tells it to and keeps the last request. The rules themselves are the
// registry's, and tested there.
type stubAuthoring struct {
	status int
	answer string
	got    authoring.Request
	calls  int
}

func (s *stubAuthoring) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.calls++
	s.got = authoring.Request{}
	_ = json.NewDecoder(r.Body).Decode(&s.got)
	w.WriteHeader(s.status)
	_, _ = w.Write([]byte(s.answer))
}

// tryMessage runs one message command. The commands keep their flags in
// package variables, so every flag is reset to its default first: a flag from
// an earlier run in the same test must not leak into this one.
func tryMessage(t *testing.T, args ...string) (stdout, stderr *bytes.Buffer, err error) {
	t.Helper()
	resetMessageFlags(t)
	t.Cleanup(func() { resetMessageFlags(t) })
	stdout, stderr = &bytes.Buffer{}, &bytes.Buffer{}
	resetRootIO(t, stdout, stderr)
	rootCmd.SetArgs(append([]string{"message"}, args...))
	err = rootCmd.Execute()
	return stdout, stderr, err
}

func resetMessageFlags(t *testing.T) {
	t.Helper()
	for _, cmd := range walkCommands(messageCmd, []*cobra.Command{}) {
		cmd.Flags().VisitAll(func(f *pflag.Flag) {
			if list, ok := f.Value.(pflag.SliceValue); ok {
				_ = list.Replace(nil)
			} else if err := f.Value.Set(f.DefValue); err != nil {
				t.Fatal(err)
			}
			f.Changed = false
		})
	}
}

// contentFolder is an initialized content folder and the registry that knows
// its rules, both configured; the working directory is the folder's parent.
func contentFolder(t *testing.T) (string, *stubAuthoring) {
	t.Helper()
	dir := t.TempDir()
	stub := &stubAuthoring{status: 200, answer: `{"issues":[]}`}
	srv := httptest.NewServer(stub)
	t.Cleanup(srv.Close)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("INTROPY_REGISTRY_URL", srv.URL)
	t.Setenv("INTROPY_REGISTRY_PATH", "registry")
	t.Chdir(dir)
	runMessage(t, "init", "example", "--base-url", "https://registry.example.com")
	if stub.calls != 0 {
		t.Error("message init contacted the registry, which may not run yet")
	}
	writeFileT(t, filepath.Join(dir, "order.json"), "{}")
	return filepath.Join(dir, "registry"), stub
}

// ordersContent is a content folder whose registry builds it into
// ordersExport.
func ordersContent(t *testing.T) string {
	t.Helper()
	content, stub := contentFolder(t)
	stub.answer = `{"issues":[],"export":` + ordersExport + `}`
	return content
}

func wantAll(t *testing.T, what, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("%s is missing %q:\n%s", what, want, got)
		}
	}
}

func TestMessageCreate(t *testing.T) {
	content, stub := contentFolder(t)
	args := []string{"create", "com.acme.order.placed", "--group", "com.acme.order", "--schema", "order.json", "--label", "a:b=c=d", "--require", "subject,time", "--replaces", "com.acme.order.made", "--removal", "2099-06-01"}

	stub.status, stub.answer = 422, `{"title":"the registry does not build with this change","reason":"build","issues":[{"level":"error","file":"messagegroups/m.yaml","message":"missing label \"a:b\""}]}`
	_, _, err := tryMessage(t, args...)
	if exitCode(err) != 1 {
		t.Fatalf("err = %v", err)
	}
	wantAll(t, "the refusal", err.Error(), "message create: the registry does not build", `messagegroups/m.yaml: missing label "a:b"`)
	if _, err := os.Stat(filepath.Join(content, "messagegroups")); !os.IsNotExist(err) {
		t.Error("a refused message left files behind")
	}

	stub.status, stub.answer = 200, `{"files":{"messagegroups/com.acme.order/m.yaml":"eA=="},"schema":"/schemagroups/g/schemas/placed.v1","issues":[
		{"level":"warning","file":"messagegroups/com.acme.order/m.yaml","message":"mine"},{"level":"warning","file":"other.yaml","message":"not mine"}]}`
	stdout, stderr := runMessage(t, args...)
	if stdout.Len() != 0 || strings.Contains(stderr.String(), "not mine") {
		t.Errorf("stdout = %q, stderr = %s", stdout, stderr)
	}
	wantAll(t, "create", stderr.String(), "created message com.acme.order.placed in group com.acme.order", "created schema /schemagroups/g/schemas/placed.v1 @ version 1",
		"deprecated message com.acme.order.made", "wrote   registry/messagegroups/com.acme.order/m.yaml", "warning: messagegroups/com.acme.order/m.yaml: mine", "next:   commit")
	if data, _ := os.ReadFile(filepath.Join(content, "messagegroups/com.acme.order/m.yaml")); string(data) != "x" {
		t.Errorf("written = %q", data)
	}
	got := stub.got
	if got.Operation != "create" || got.Message != "com.acme.order.placed" || got.Group != "com.acme.order" || string(got.Schema) != "{}" || got.Labels["a:b"] != "c=d" ||
		strings.Join(got.Require, " ") != "subject time" || got.Replaces != "com.acme.order.made" || got.Deprecation.Removal.Format("2006-01-02") != "2099-06-01" || got.Files["registry.yaml"] == nil {
		t.Errorf("request = %+v", got)
	}

	stub.status, stub.answer = 422, `{"title":"message m: already exists","reason":"exists"}`
	if _, _, err := tryMessage(t, args...); err == nil || !strings.Contains(err.Error(), "intropy message version") {
		t.Errorf("err = %v, want a pointer to message version", err)
	}
}

func TestMessageVersion(t *testing.T) {
	_, stub := contentFolder(t)
	stub.answer = `{"files":{"schemagroups/g/s.v1/2.json":"e30="},"schema":"/schemagroups/g/schemas/s.v1","version":"/schemagroups/g/schemas/s.v1/versions/2","default":"/schemagroups/g/schemas/s.v1/versions/1","issues":[]}`
	_, stderr := runMessage(t, "version", "com.acme.order.placed", "--schema", "order.json")
	wantAll(t, "version", stderr.String(), "added version 2 of /schemagroups/g/schemas/s.v1", "version 1 stays the default", "wrote   registry/schemagroups/g/s.v1/2.json")
	if stub.got.Operation != "version" || stub.got.Message != "com.acme.order.placed" {
		t.Errorf("request = %+v", stub.got)
	}
	stub.status, stub.answer = 422, `{"title":"does not build","reason":"breaking","issues":[]}`
	if _, _, err := tryMessage(t, "version", "com.acme.order.placed", "--schema", "order.json"); err == nil || !strings.Contains(err.Error(), "--replaces com.acme.order.placed") {
		t.Errorf("err = %v, want a pointer to create --replaces", err)
	}
	stub.status, stub.answer = 405, ``
	if _, _, err := tryMessage(t, "version", "com.acme.order.placed", "--schema", "order.json"); !errors.Is(err, authoring.ErrUnsupported) || exitCode(err) != 1 {
		t.Errorf("err = %v, want the registry's lack of authoring named", err)
	}
}

func TestMessageDeprecate(t *testing.T) {
	_, stub := contentFolder(t)
	stub.answer = `{"files":{"schemagroups/g/s.v1/schema.yaml":"eA=="},"version":"/schemagroups/g/schemas/s.v1/versions/1","issues":[]}`
	_, stderr := runMessage(t, "deprecate", "com.acme.order.placed@1", "--effective", "2099-01-15", "--removal", "2099-06-01T12:00:00Z", "--alternative", "2")
	wantAll(t, "deprecate", stderr.String(), "deprecated /schemagroups/g/schemas/s.v1/versions/1", "schema.yaml")
	if d := stub.got.Deprecation; stub.got.Message != "com.acme.order.placed" || stub.got.SchemaVersion != "1" || d.Alternative != "2" || d.Effective == nil || d.Removal.Hour() != 12 {
		t.Errorf("request = %+v", stub.got)
	}
	_, stderr = runMessage(t, "deprecate", "com.acme.order.placed", "--effective", "2099-01-15")
	wantAll(t, "deprecate", stderr.String(), "deprecated message com.acme.order.placed")
	if stub.got.SchemaVersion != "" || stub.got.Deprecation.Removal != nil {
		t.Errorf("request = %+v", stub.got)
	}
}

func TestMessageCheck(t *testing.T) {
	content, stub := contentFolder(t)
	stdout, _ := runMessage(t, "check")
	wantAll(t, "check without git", stdout.String(), "ok: the content is valid, no published versions to compare with")
	if stub.got.Base != nil {
		t.Errorf("base = %v, want none", stub.got.Base)
	}

	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "content"}} {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	writeFileT(t, filepath.Join(content, "labels.yaml"), "uncommitted")
	stub.answer = `{"issues":[{"level":"warning","file":"a.yaml","message":"careful"}],"published":{"checked":3}}`
	stdout, stderr := runMessage(t, "check")
	wantAll(t, "check", stdout.String(), "3 published version(s) unchanged since ")
	wantAll(t, "check", stderr.String(), "warning: a.yaml: careful")
	if stub.got.Base["registry.yaml"] == nil || stub.got.Base["labels.yaml"] != nil || stub.got.Files["labels.yaml"] == nil {
		t.Errorf("request = %+v, want the commit as base and the working tree as files", stub.got)
	}

	stub.answer = `{"issues":[{"level":"error","file":"a.yaml","message":"broken"}],"published":{"checked":3,"violations":["/v/1 changed (1.json)"]}}`
	stdout, stderr, err := tryMessage(t, "check")
	if exitCode(err) != 1 || stdout.Len() != 0 || !strings.Contains(err.Error(), "2 problem(s)") {
		t.Errorf("err = %v, stdout = %q", err, stdout)
	}
	wantAll(t, "check", stderr.String(), "error: a.yaml: broken", "error: /v/1 changed (1.json)", "intropy message version")

	// A gate must not pass on a comparison that was not made.
	stub.answer = `{"issues":[]}`
	if _, _, err := tryMessage(t, "check"); exitCode(err) != 1 {
		t.Errorf("err = %v, want a failure when the comparison is missing", err)
	}
}

func TestMessageAuthoringUsageErrors(t *testing.T) {
	_, stub := contentFolder(t)
	for _, args := range [][]string{
		{"init", "example"},
		{"create", "m.x", "--schema", "order.json"},
		{"create", "m.x", "--group", "m"},
		{"create", "m.x", "--group", "m", "--schema", "absent.json"},
		{"create", "m.x", "--group", "m", "--schema", "order.json", "--label", "no-value"},
		{"create", "m.x", "--group", "m", "--schema", "order.json", "--label", "a=1", "--label", "a=2"},
		{"create", "m.x", "--group", "m", "--schema", "order.json", "--removal", "2099-01-01"},
		{"create", "m.x", "--group", "m", "--schema", "order.json", "--replaces", "m.y", "--removal", "soon"},
		{"version", "m.x"},
		{"deprecate", "m.x"},
		{"deprecate", "m.x@", "--effective", "2099-01-01"},
	} {
		if _, _, err := tryMessage(t, args...); exitCode(err) != 2 {
			t.Errorf("message %v: err = %v, want a usage error", args, err)
		}
	}
	if stub.calls != 0 {
		t.Error("a usage error contacted the registry")
	}
	if _, _, err := tryMessage(t, "check", "--registry-path", t.TempDir()); err == nil || !strings.Contains(err.Error(), "intropy message init") {
		t.Errorf("err = %v, want a pointer to message init", err)
	}
	t.Setenv("INTROPY_REGISTRY_PATH", "")
	_, _, err := tryMessage(t, "check")
	if exitCode(err) != 2 {
		t.Fatalf("err = %v, want a usage error without a content folder", err)
	}
	wantAll(t, "the error", err.Error(), "--registry-path", "INTROPY_REGISTRY_PATH", "registryPath")
	t.Setenv("INTROPY_REGISTRY_PATH", "registry")
	t.Setenv("INTROPY_REGISTRY_URL", "")
	if _, _, err := tryMessage(t, "check"); exitCode(err) != 2 || !strings.Contains(err.Error(), "--registry-url") {
		t.Errorf("err = %v, want a usage error without a registry", err)
	}
}

func TestMessageShowDetails(t *testing.T) {
	contentFolder(t)
	stub := &stubAuthoring{status: 200, answer: `{"messagegroups":{"g":{"messagegroupid":"g","messages":{"m":{"messageid":"m","versions":{"1":{"versionid":"1","isdefault":true,
		"description":"An order, placed.","labels":{"a:b":"c"},"dataschemaxid":"/schemagroups/g/schemas/s",
		"deprecated":{"removal":"2099-06-01T00:00:00Z","alternative":"/messagegroups/g/messages/m.v2"}}}}}}},
		"schemagroups":{"g":{"schemagroupid":"g","schemas":{"s":{"schemaid":"s","versions":{
		"1":{"versionid":"1","deprecated":{"effective":"2099-01-15T00:00:00Z"}},"2":{"versionid":"2","isdefault":true,"format":"XSD/1.0"}}}}}}}`}
	srv := httptest.NewServer(stub)
	defer srv.Close()
	stdout, _ := runMessage(t, "show", "m", "--registry-url", srv.URL)
	wantAll(t, "show", stdout.String(), "description: An order, placed.", "label:     a:b=c", "deprecated: removal 2099-06-01, use /messagegroups/g/messages/m.v2",
		"format:    XSD/1.0", "versions:  1 (deprecated: effective 2099-01-15), 2 (default)", "registry:  "+srv.URL)
}

// Unpublished edits must not pass for the registry's contracts: a configured
// folder is where changes are written, and is read only when asked for.
func TestRegistryReaderReadsAFolderOnlyWhenAsked(t *testing.T) {
	content := ordersContent(t)
	url := os.Getenv("INTROPY_REGISTRY_URL")
	if r, err := registryReader("", ""); err != nil || r.Source() != url {
		t.Errorf("reader = %v, %v, want the registry", r, err)
	}
	stdout, _ := runMessage(t, "list", "--registry-path", content)
	wantAll(t, "list", stdout.String(), "io.example.orders.created")
}
