package xregistry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// readers serves testdata/export.json through every Reader.
func readers(t *testing.T) map[string]Reader {
	t.Helper()
	path := filepath.Join("testdata", "export.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/export" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	client, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]Reader{"client": client, "file": NewFile(path)}
}

func TestReadersReturnTheSameDocument(t *testing.T) {
	docs := map[string]*Export{}
	for name, r := range readers(t) {
		doc, err := r.Export(context.Background())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		docs[name] = doc
	}
	if !reflect.DeepEqual(docs["client"], docs["file"]) {
		t.Error("the client and the file read different documents")
	}
}

func TestReadersResolveTheSameContract(t *testing.T) {
	var contracts []*Contract
	for name, r := range readers(t) {
		doc, err := r.Export(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		c, err := ResolveContract(doc, "io.example.product.export", now)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		contracts = append(contracts, c)
	}
	if !reflect.DeepEqual(contracts[0], contracts[1]) {
		t.Errorf("contracts differ:\n%+v\n%+v", contracts[0], contracts[1])
	}
}

func TestReaderSourcesAndURLs(t *testing.T) {
	client, _ := New("https://registry.example/")
	if client.Source() != "https://registry.example" || client.URL("/schemagroups/g") != "https://registry.example/schemagroups/g" {
		t.Errorf("client: source %q url %q", client.Source(), client.URL("/schemagroups/g"))
	}
	f := NewFile("export.json")
	if f.Source() != "export.json" || f.URL("/schemagroups/g") != "" {
		t.Errorf("file: source %q url %q", f.Source(), f.URL("/schemagroups/g"))
	}
}

func TestFileReportsAMissingOrBrokenExport(t *testing.T) {
	dir := t.TempDir()
	if _, err := NewFile(filepath.Join(dir, "absent.json")).Export(context.Background()); err == nil {
		t.Error("missing file: no error")
	}
	broken := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(broken, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFile(broken).Export(context.Background()); err == nil || !strings.Contains(err.Error(), broken) {
		t.Errorf("broken file: err = %v, want it named", err)
	}
}
