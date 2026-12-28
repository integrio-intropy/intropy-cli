package xregistry

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// bundleOrigin stands in for the registry host while references resolve.
// Registry documents reference each other host-relatively and never by
// hostname (the registry's authoring rule), so any origin resolves them the
// same way, and one that cannot be a real host cannot capture a foreign URL.
const bundleOrigin = "https://registry.invalid"

// Bundle makes a schema version self-contained, so a vendored copy needs no
// registry to resolve. Every registry schema the document references,
// directly or through another, is embedded under the root's $defs, keyed by
// its xid, and each reference is rewritten to a local JSON Pointer.
// References outside the registry are left as they are.
//
// A document with no registry references is returned unchanged, with
// bundled false. load returns a referenced version's document by xid.
func Bundle(document []byte, xid string, load func(xid string) ([]byte, error)) ([]byte, bool, error) {
	var root any
	if err := json.Unmarshal(document, &root); err != nil {
		return nil, false, fmt.Errorf("parse %s: %w", xid, err)
	}
	b := &bundler{
		rootURL:    bundleOrigin + xid,
		load:       load,
		defs:       map[string]any{},
		inProgress: map[string]bool{},
	}
	if err := b.rewrite(root, b.rootURL, "", true); err != nil {
		return nil, false, err
	}
	if len(b.defs) == 0 {
		return document, false, nil
	}
	// An $id below a document's root starts a resource of its own: the
	// bundle's #/$defs pointers inside it would resolve against it, not
	// against the bundle.
	if len(b.nestedIDs) > 0 {
		return nil, false, fmt.Errorf("%s cannot be bundled: it declares $id below a schema root (%s)", xid, strings.Join(b.nestedIDs, ", "))
	}
	obj, ok := root.(map[string]any)
	if !ok {
		return nil, false, fmt.Errorf("%s is not an object schema; its references cannot be embedded", xid)
	}
	defs, _ := obj["$defs"].(map[string]any)
	if defs == nil {
		defs = map[string]any{}
	}
	for key, schema := range b.defs {
		if _, taken := defs[key]; taken {
			return nil, false, fmt.Errorf("%s already defines $defs %q", xid, key)
		}
		defs[key] = schema
	}
	obj["$defs"] = defs
	note := fmt.Sprintf("Bundled from %s: the registry schemas it references are embedded under $defs.", xid)
	if existing, ok := obj["$comment"].(string); ok && existing != "" {
		note = existing + " " + note
	}
	obj["$comment"] = note
	out, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return nil, false, err
	}
	return append(out, '\n'), true, nil
}

type bundler struct {
	rootURL    string
	load       func(string) ([]byte, error)
	defs       map[string]any
	inProgress map[string]bool
	nestedIDs  []string // $id values declared below a document's root
}

// dataKeywords hold instance data, where a "$ref" key is a value, not a reference.
var dataKeywords = map[string]bool{"const": true, "enum": true, "default": true, "examples": true}

// rewrite walks one document fetched from docURL. prefix is the JSON Pointer
// where that document lives in the bundle: empty for the root, under $defs
// for an embedded one, so its internal references keep pointing into itself.
// top is true for the document's root node, the one place $id is allowed.
func (b *bundler) rewrite(node any, docURL, prefix string, top bool) error {
	switch n := node.(type) {
	case []any:
		for _, item := range n {
			if err := b.rewrite(item, docURL, prefix, false); err != nil {
				return err
			}
		}
	case map[string]any:
		if id, ok := n["$id"].(string); ok && !top {
			b.nestedIDs = append(b.nestedIDs, id)
		}
		for k, v := range n {
			if dataKeywords[k] {
				continue
			}
			if ref, ok := v.(string); ok && k == "$ref" {
				local, err := b.ref(ref, docURL, prefix)
				if err != nil {
					return err
				}
				n[k] = local
				continue
			}
			if err := b.rewrite(v, docURL, prefix, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func (b *bundler) ref(ref, docURL, prefix string) (string, error) {
	if strings.HasPrefix(ref, "#") {
		return localPointer(prefix, ref[1:])
	}
	base, err := url.Parse(docURL)
	if err != nil {
		return "", err
	}
	target, err := base.Parse(ref)
	if err != nil {
		return "", fmt.Errorf("$ref %q: %w", ref, err)
	}
	fragment := target.Fragment
	target.Fragment, target.RawFragment = "", ""
	targetURL := target.String()
	if targetURL == b.rootURL {
		return localPointer("", fragment)
	}
	xid, inRegistry := strings.CutPrefix(targetURL, bundleOrigin)
	if !inRegistry || !strings.HasPrefix(xid, "/") {
		return ref, nil // outside the registry: consumers fetch it themselves
	}
	key := strings.TrimPrefix(xid, "/")
	embedded := "/$defs/" + escapePointer(key)
	if _, done := b.defs[key]; !done && !b.inProgress[key] {
		b.inProgress[key] = true
		body, err := b.load(xid)
		if err != nil {
			return "", err
		}
		var schema any
		if err := json.Unmarshal(body, &schema); err != nil {
			return "", fmt.Errorf("parse %s: %w", xid, err)
		}
		if obj, ok := schema.(map[string]any); ok {
			// Only a schema resource's root may declare its dialect, and an
			// embedded document is no longer one: with its $id it would be a
			// resource of its own, and the bundle's pointers inside it would
			// resolve against it.
			delete(obj, "$schema")
			delete(obj, "$id")
		}
		if err := b.rewrite(schema, targetURL, embedded, true); err != nil {
			return "", err
		}
		b.defs[key] = schema
		delete(b.inProgress, key)
	}
	return localPointer(embedded, fragment)
}

// localPointer joins where a document lives in the bundle with a fragment
// inside it. Plain-name fragments ($anchor) are not followed.
func localPointer(prefix, fragment string) (string, error) {
	if fragment != "" && !strings.HasPrefix(fragment, "/") {
		return "", fmt.Errorf("$ref fragment %q names an anchor; only JSON Pointer fragments can be bundled", fragment)
	}
	return "#" + prefix + fragment, nil
}

func escapePointer(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}
