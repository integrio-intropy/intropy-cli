package system

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/integrio-intropy/intropy-cli/internal/contracts"
	"github.com/integrio-intropy/intropy-cli/internal/template"
	"github.com/integrio-intropy/intropy-cli/internal/template/templatetest"
)

// Pins move with the host or not at all: a host edited by hand refuses the
// update, and the lock must not be left ahead of it.
func TestUpdateWritesPinsOnlyWithTheHost(t *testing.T) {
	fakeGraph(t, `[]`)
	lib := templatetest.NewLibrary(t, "v1", map[string]string{
		"system-host/template.yaml": `apiVersion: intropy.io/v1
kind: Template
metadata:
  name: system-host
spec:
  parameters:
    type: object
    properties:
      name: {type: string}
      components: {type: array}
      messages: {type: array}
      topics: {type: array}
      ports: {type: array}
      endpoints: {type: array}
`,
		"system-host/skeleton/Messages.cs.tmpl": "{{ range .messages }}{{ .name }} {{ .schema }}\n{{ end }}",
	})
	const message, xid = "io.example.orders.shipped", "/schemagroups/g/schemas/shipped.v1"
	pin := func(version string) contracts.Pin {
		return contracts.Pin{Message: message, Group: "g", Schema: xid, SchemaID: "shipped.v1", SchemaVersion: xid + "/versions/" + version,
			Format: "JsonSchema/draft/2020-12", Contract: "Shipped", Document: []byte(`{"v":` + version + `}`)}
	}

	ws := t.TempDir()
	host, project := filepath.Join(ws, "host"), filepath.Join(ws, "Contracts")
	writeSharedLibrary(t, project)
	if _, _, err := contracts.Vendor(project, pin("1")); err != nil {
		t.Fatal(err)
	}
	if err := template.WriteScaffold(host, template.Scaffold{
		SchemaVersion: template.ScaffoldSchemaVersion, Template: "system-host", Owner: "o", Repo: "r", Version: "v1", Role: template.RoleSystemHost,
		Values: map[string]any{
			"name": "order-flow", "components": []any{}, "topics": []any{}, "ports": []any{}, "endpoints": []any{},
			"messages": []any{map[string]any{"name": message, "schema": xid + "/versions/1"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := template.WriteScaffold(filepath.Join(ws, "loader"), template.Scaffold{
		SchemaVersion: template.ScaffoldSchemaVersion, Template: "loader", BlockKind: template.BlockKindLoader,
		Values: map[string]any{"appId": "loader", "port": "out", "subscribes": message, "channel": "shipments", "payloadType": "Shipped"},
	}); err != nil {
		t.Fatal(err)
	}
	messages := filepath.Join(host, "Messages.cs")
	write := func(content string) {
		if err := os.WriteFile(messages, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pinned := func() string {
		lock, err := contracts.Load(project)
		if err != nil {
			t.Fatal(err)
		}
		e, _ := lock.Entry(message)
		doc, err := os.ReadFile(filepath.Join(project, filepath.FromSlash(e.File)))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimPrefix(e.SchemaVersion, xid+"/versions/") + " " + string(doc)
	}
	update := func(dryRun bool) (string, error) {
		change, err := contracts.Plan(project, pin("2"))
		if err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		err = Update(t.Context(), UpdateOptions{StartDir: ws, Stdout: io.Discard, Stderr: &stderr, Source: lib.Source(t), Pins: change, DryRun: dryRun})
		return stderr.String(), err
	}

	write("edited by hand\n")
	if _, err := update(false); err == nil || !strings.Contains(err.Error(), "Messages.cs") {
		t.Fatalf("err = %v, want the edited host refused", err)
	}
	if got := pinned(); got != `1 {"v":1}` {
		t.Errorf("a refused update left the lock at %s", got)
	}

	write(message + " " + xid + "/versions/1\n")
	if stderr, err := update(true); err != nil {
		t.Fatalf("dry run: %v\n%s", err, stderr)
	}
	if got := pinned(); got != `1 {"v":1}` {
		t.Errorf("a dry run left the lock at %s", got)
	}
	if stderr, err := update(false); err != nil {
		t.Fatalf("update: %v\n%s", err, stderr)
	}
	if got := pinned(); got != `2 {"v":2}` {
		t.Errorf("the lock is at %s, want version 2", got)
	}
	if got, _ := os.ReadFile(messages); !strings.Contains(string(got), "/versions/2") {
		t.Errorf("host = %s, want version 2", got)
	}
}

func writeSharedLibrary(t *testing.T, dir string) {
	t.Helper()
	if err := template.WriteScaffold(dir, template.Scaffold{
		SchemaVersion: template.ScaffoldSchemaVersion, Template: "shared-contracts", Role: template.RoleSharedLibrary,
		Values: map[string]any{"name": "Contracts"},
	}); err != nil {
		t.Fatal(err)
	}
}
