package contracts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pin(message string) Pin {
	return Pin{
		Message:       message,
		Group:         "io.example.product",
		Schema:        "/schemagroups/io.example.product/schemas/product-export.v1",
		SchemaID:      "product-export.v1",
		SchemaVersion: "/schemagroups/io.example.product/schemas/product-export.v1/versions/2",
		Format:        "JsonSchema/draft/2020-12",
		Contract:      "ProductExport",
		Document:      []byte("{\"type\": \"object\"}\n"),
	}
}

func TestLoadWithoutALockPinsNothing(t *testing.T) {
	l, err := Load(t.TempDir())
	if err != nil || len(l.Messages) != 0 {
		t.Fatalf("lock=%+v err=%v", l, err)
	}
}

func TestVendorWritesTheDocumentAndTheEntry(t *testing.T) {
	dir := t.TempDir()
	e, added, err := Vendor(dir, pin("io.example.product.export"))
	if err != nil || !added {
		t.Fatalf("added=%v err=%v", added, err)
	}
	if e.File != "schemas/io.example.product.export/product-export.v1.schema.json" {
		t.Errorf("file = %q", e.File)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(e.File))); string(got) != "{\"type\": \"object\"}\n" {
		t.Errorf("vendored %q", got)
	}
	l, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := l.Entry("io.example.product.export")
	if !ok || got != e || len(got.SHA256) != 64 {
		t.Errorf("entry = %+v, want %+v", got, e)
	}
}

func TestVendorNeverMovesAnExistingPin(t *testing.T) {
	dir := t.TempDir()
	first, _, _ := Vendor(dir, pin("io.example.product.export"))
	moved := pin("io.example.product.export")
	moved.SchemaVersion = "/schemagroups/io.example.product/schemas/product-export.v1/versions/3"
	moved.Document = []byte("{}")
	got, added, err := Vendor(dir, moved)
	if err != nil || added || got != first {
		t.Fatalf("added=%v err=%v got=%+v, want the first pin kept", added, err, got)
	}
	if doc, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(first.File))); string(doc) == "{}" {
		t.Error("the vendored document was overwritten")
	}
}

func TestSaveSortsByMessage(t *testing.T) {
	dir := t.TempDir()
	for _, m := range []string{"b.message", "a.message"} {
		p := pin(m)
		if _, _, err := Vendor(dir, p); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := os.ReadFile(filepath.Join(dir, LockFileName))
	if strings.Index(string(data), "a.message") > strings.Index(string(data), "b.message") {
		t.Errorf("lock not sorted:\n%s", data)
	}
}

func TestVendorPicksTheXSDExtension(t *testing.T) {
	if got := DocumentPath("io.example.edi.order", "order.v1", "XSD/1.0"); got != "schemas/io.example.edi.order/order.v1.xsd" {
		t.Errorf("got %q", got)
	}
}

func TestLoadRefusesABrokenLock(t *testing.T) {
	cases := map[string]string{
		`{"lockVersion": 2, "messages": []}`:                                    "lockVersion is 2",
		`{"lockVersion": 1, "messages": [{"message": "m"}]}`:                    "needs message, schemaVersion, contract and file",
		`{"lockVersion": 1, "messages": [` + entryJSON + `,` + entryJSON + `]}`: "pinned twice",
	}
	for body, want := range cases {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, LockFileName), []byte(body), 0o644)
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", body, err, want)
		}
	}
}

const entryJSON = `{"message": "m", "schemaVersion": "/s/versions/1", "contract": "M", "file": "schemas/m/s.schema.json"}`

func TestPinsOnly(t *testing.T) {
	dir := t.TempDir()
	if PinsOnly(dir) {
		t.Error("an empty folder holds no pins")
	}
	if _, _, err := Vendor(dir, pin("io.example.product.export")); err != nil {
		t.Fatal(err)
	}
	if !PinsOnly(dir) {
		t.Error("a folder with only the lock and schemas/ is pins only")
	}
	os.WriteFile(filepath.Join(dir, "Contracts.csproj"), []byte("<Project/>"), 0o644)
	if PinsOnly(dir) {
		t.Error("a folder with a project file is not pins only")
	}
}
