package xregistry

import (
	"context"
	"errors"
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
	data, err := os.ReadFile(filepath.Join("testdata", "export.json"))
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
	return map[string]Reader{"client": client, "document": NewDocument("content", func(context.Context) ([]byte, error) { return data, nil })}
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
	if !reflect.DeepEqual(docs["client"], docs["document"]) {
		t.Error("the client and the document reader read different documents")
	}
}

func TestReadersResolveTheSameContract(t *testing.T) {
	var contracts []*Contract
	for name, r := range readers(t) {
		doc, err := r.Export(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		c, err := ResolveContract(doc, "io.example.product.export", "", now)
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
	f := NewDocument("content", nil)
	if f.Source() != "content" || f.URL("/schemagroups/g") != "" {
		t.Errorf("document: source %q url %q", f.Source(), f.URL("/schemagroups/g"))
	}
}

func TestDocumentReportsWhatItCannotRead(t *testing.T) {
	gone := errors.New("gone")
	if _, err := NewDocument("content", func(context.Context) ([]byte, error) { return nil, gone }).Export(context.Background()); !errors.Is(err, gone) {
		t.Errorf("err = %v, want the load's own", err)
	}
	if _, err := NewDocument("content", func(context.Context) ([]byte, error) { return []byte("{"), nil }).Export(context.Background()); err == nil || !strings.Contains(err.Error(), "content") {
		t.Errorf("broken document: err = %v, want the source named", err)
	}
}
