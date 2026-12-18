package xregistry

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// loader serves documents by xid and counts loads.
func loader(docs map[string]string, loads *int) func(string) ([]byte, error) {
	return func(xid string) ([]byte, error) {
		*loads++
		d, ok := docs[xid]
		if !ok {
			return nil, fmt.Errorf("no document %s", xid)
		}
		return []byte(d), nil
	}
}

func bundled(t *testing.T, root, xid string, docs map[string]string) (map[string]any, bool, int) {
	t.Helper()
	loads := 0
	out, ok, err := Bundle([]byte(root), xid, loader(docs, &loads))
	if err != nil {
		t.Fatalf("Bundle: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	return doc, ok, loads
}

func TestBundleLeavesASelfContainedSchemaByteForByte(t *testing.T) {
	src := "{\n  \"type\": \"object\",\n  \"properties\": {\"a\": {\"$ref\": \"#/$defs/A\"}},\n  \"$defs\": {\"A\": {\"type\": \"string\"}}\n}\n"
	out, ok, err := Bundle([]byte(src), "/schemagroups/g/schemas/s/versions/1", loader(nil, new(int)))
	if err != nil || ok || string(out) != src {
		t.Fatalf("ok=%v err=%v out=%q, want the input unchanged", ok, err, out)
	}
}

func TestBundleEmbedsHostRelativeReferences(t *testing.T) {
	other := "/schemagroups/g/schemas/other/versions/1"
	doc, ok, _ := bundled(t,
		`{"properties": {"p": {"$ref": "`+other+`#/$defs/Inner"}, "q": {"$ref": "`+other+`"}}}`,
		"/schemagroups/g/schemas/s/versions/1",
		map[string]string{other: `{"$schema": "https://json-schema.org/draft/2020-12/schema", "properties": {"i": {"$ref": "#/$defs/Inner"}}, "$defs": {"Inner": {"type": "integer"}}}`},
	)
	if !ok {
		t.Fatal("want bundled")
	}
	props := doc["properties"].(map[string]any)
	key := "schemagroups~1g~1schemas~1other~1versions~11"
	if got := props["p"].(map[string]any)["$ref"]; got != "#/$defs/"+key+"/$defs/Inner" {
		t.Errorf("p.$ref = %v", got)
	}
	if got := props["q"].(map[string]any)["$ref"]; got != "#/$defs/"+key {
		t.Errorf("q.$ref = %v", got)
	}
	embedded := doc["$defs"].(map[string]any)["schemagroups/g/schemas/other/versions/1"].(map[string]any)
	if _, has := embedded["$schema"]; has {
		t.Error("an embedded schema must not declare $schema")
	}
	inner := embedded["properties"].(map[string]any)["i"].(map[string]any)["$ref"]
	if inner != "#/$defs/"+key+"/$defs/Inner" {
		t.Errorf("the embedded document's own reference = %v, want it pointing into its new home", inner)
	}
	if !strings.Contains(doc["$comment"].(string), "Bundled from /schemagroups/g/schemas/s/versions/1") {
		t.Errorf("$comment = %v", doc["$comment"])
	}
}

func TestBundleResolvesPathRelativeAndChainedReferences(t *testing.T) {
	v1 := "/schemagroups/g/schemas/s/versions/1"
	c := "/schemagroups/g/schemas/c/versions/1"
	doc, _, loads := bundled(t,
		`{"properties": {"prev": {"$ref": "1"}}}`,
		"/schemagroups/g/schemas/s/versions/2",
		map[string]string{
			v1: `{"properties": {"c": {"$ref": "/schemagroups/g/schemas/c/versions/1"}}}`,
			c:  `{"type": "string"}`,
		},
	)
	defs := doc["$defs"].(map[string]any)
	if _, ok := defs["schemagroups/g/schemas/s/versions/1"]; !ok {
		t.Errorf("the sibling version is not embedded: %v", defs)
	}
	if _, ok := defs["schemagroups/g/schemas/c/versions/1"]; !ok {
		t.Errorf("the chained reference is not embedded: %v", defs)
	}
	if loads != 2 {
		t.Errorf("loads = %d, want each referenced document once", loads)
	}
}

func TestBundleTerminatesOnCycles(t *testing.T) {
	root := "/schemagroups/g/schemas/a/versions/1"
	b := "/schemagroups/g/schemas/b/versions/1"
	doc, _, loads := bundled(t,
		`{"properties": {"b": {"$ref": "`+b+`"}}}`,
		root,
		map[string]string{b: `{"properties": {"a": {"$ref": "` + root + `"}, "self": {"$ref": "#"}}}`},
	)
	embedded := doc["$defs"].(map[string]any)["schemagroups/g/schemas/b/versions/1"].(map[string]any)
	props := embedded["properties"].(map[string]any)
	if props["a"].(map[string]any)["$ref"] != "#" {
		t.Errorf("a reference back to the root = %v, want #", props["a"])
	}
	if props["self"].(map[string]any)["$ref"] != "#/$defs/schemagroups~1g~1schemas~1b~1versions~11" {
		t.Errorf("self reference = %v", props["self"])
	}
	if loads != 1 {
		t.Errorf("loads = %d", loads)
	}
}

func TestBundleLeavesExternalReferencesAlone(t *testing.T) {
	src := `{"properties": {"x": {"$ref": "https://json.example/x.json"}, "y": {"$ref": "/schemagroups/g/schemas/y/versions/1"}}}`
	doc, _, _ := bundled(t, src, "/schemagroups/g/schemas/s/versions/1", map[string]string{"/schemagroups/g/schemas/y/versions/1": `{}`})
	if got := doc["properties"].(map[string]any)["x"].(map[string]any)["$ref"]; got != "https://json.example/x.json" {
		t.Errorf("external $ref = %v", got)
	}
}

func TestBundleRefusesAnchorReferences(t *testing.T) {
	_, _, err := Bundle([]byte(`{"$ref": "/schemagroups/g/schemas/o/versions/1#name"}`), "/schemagroups/g/schemas/s/versions/1",
		loader(map[string]string{"/schemagroups/g/schemas/o/versions/1": `{}`}, new(int)))
	if err == nil || !strings.Contains(err.Error(), "anchor") {
		t.Fatalf("err = %v", err)
	}
}

// An embedded document with its $id would be a resource of its own, and
// the bundle's #/$defs pointers inside it would resolve against it.
func TestBundleDropsTheEmbeddedDocumentsID(t *testing.T) {
	other := "/schemagroups/g/schemas/other/versions/1"
	doc, ok, _ := bundled(t,
		`{"$id": "https://example.org/root.json", "properties": {"p": {"$ref": "`+other+`"}}}`,
		"/schemagroups/g/schemas/s/versions/1",
		map[string]string{other: `{"$id": "https://example.org/other.json", "properties": {"i": {"$ref": "#/$defs/Inner"}}, "$defs": {"Inner": {"type": "integer"}}}`},
	)
	if !ok {
		t.Fatal("want bundled")
	}
	if doc["$id"] != "https://example.org/root.json" {
		t.Errorf("root $id = %v, want it kept: the root is the bundle's resource", doc["$id"])
	}
	embedded := doc["$defs"].(map[string]any)["schemagroups/g/schemas/other/versions/1"].(map[string]any)
	if _, has := embedded["$id"]; has {
		t.Error("an embedded schema must not declare $id")
	}
}

func TestBundleRefusesANestedID(t *testing.T) {
	other := "/schemagroups/g/schemas/other/versions/1"
	_, _, err := Bundle([]byte(`{"properties": {"p": {"$ref": "`+other+`"}}}`), "/schemagroups/g/schemas/s/versions/1", func(string) ([]byte, error) {
		return []byte(`{"$defs": {"Inner": {"$id": "inner.json", "type": "integer"}}}`), nil
	})
	if err == nil || !strings.Contains(err.Error(), "declares $id below a schema root (inner.json)") {
		t.Fatalf("err = %v", err)
	}
}

func TestBundleLeavesAnUnbundledNestedIDAlone(t *testing.T) {
	in := `{"$defs": {"Inner": {"$id": "inner.json", "type": "integer"}}}`
	out, ok, err := Bundle([]byte(in), "/schemagroups/g/schemas/s/versions/1", nil)
	if err != nil || ok || string(out) != in {
		t.Errorf("out=%s ok=%v err=%v, want the document unchanged", out, ok, err)
	}
}
