package xregistry

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func fixtureExport(t *testing.T) *Export {
	t.Helper()
	body, err := os.ReadFile("testdata/export.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc Export
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	return &doc
}

var now = time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)

func TestResolveContractPinsTheDefaultVersionAndBundlesItsReferences(t *testing.T) {
	c, err := ResolveContract(fixtureExport(t), "io.example.product.export", "", now)
	if err != nil {
		t.Fatal(err)
	}
	if c.Group != "io.example.product" || c.SchemaID != "product-export.v1" {
		t.Errorf("group/schema = %q/%q", c.Group, c.SchemaID)
	}
	if want := "/schemagroups/io.example.product/schemas/product-export.v1/versions/2"; c.SchemaVersion != want {
		t.Errorf("pin = %q, want the default version %q", c.SchemaVersion, want)
	}
	if c.Format != FormatJSONSchema || !c.Bundled || len(c.Warnings) != 0 {
		t.Errorf("format=%q bundled=%v warnings=%v", c.Format, c.Bundled, c.Warnings)
	}
	var doc map[string]any
	if err := json.Unmarshal(c.Document, &doc); err != nil {
		t.Fatal(err)
	}
	ref := doc["properties"].(map[string]any)["price"].(map[string]any)["$ref"]
	if ref != "#/$defs/schemagroups~1io.example.product~1schemas~1money.v1~1versions~11" {
		t.Errorf("price.$ref = %v, want a local pointer into $defs", ref)
	}
}

func TestResolveContractKeepsASelfContainedDocument(t *testing.T) {
	c, err := ResolveContract(fixtureExport(t), "io.example.product.updated", "", now)
	if err != nil {
		t.Fatal(err)
	}
	if c.Bundled {
		t.Error("a document without registry references is not bundled")
	}
	if len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], "deprecated, removal on 2099-01-01") ||
		!strings.Contains(c.Warnings[0], "use /messagegroups/io.example.product/messages/io.example.product.export instead") {
		t.Errorf("warnings = %q", c.Warnings)
	}
}

func TestResolveContractVendorsAnXSDAsServed(t *testing.T) {
	c, err := ResolveContract(fixtureExport(t), "io.example.edi.order.received", "", now)
	if err != nil {
		t.Fatal(err)
	}
	if c.Format != FormatXSD || !strings.HasPrefix(string(c.Document), "<?xml") {
		t.Errorf("format=%q document=%q", c.Format, c.Document)
	}
}

func TestResolveContractFailures(t *testing.T) {
	doc := fixtureExport(t)
	cases := map[string]string{
		"io.example.product.legacy":        "was retired on 2021-01-01",
		"io.example.product.unschematized": "has no schema in the registry",
		"io.example.edi.order.amended":     "imports other schema documents",
	}
	for message, want := range cases {
		_, err := ResolveContract(doc, message, "", now)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", message, err, want)
		}
	}
	_, err := ResolveContract(doc, "io.example.product.missing", "", now)
	var notFound *MessageNotFoundError
	if !errors.As(err, &notFound) {
		t.Errorf("unlisted message: err = %v, want *MessageNotFoundError", err)
	}
}

func TestSimilarMessagesSuggestsTyposOnly(t *testing.T) {
	doc := fixtureExport(t)
	got := SimilarMessages(doc, "io.example.product.exprot", 3)
	if len(got) == 0 || got[0] != "io.example.product.export" {
		t.Errorf("got %v, want the export message first", got)
	}
	if got := SimilarMessages(doc, "com.other.thing", 3); len(got) != 0 {
		t.Errorf("got %v for an unrelated id, want none", got)
	}
}
