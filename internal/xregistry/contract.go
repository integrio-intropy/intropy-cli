package xregistry

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Schema formats the registry serves. A pinned contract names one, so a
// build picks the generator and validator from it.
const (
	FormatJSONSchema = "JsonSchema/draft/2020-12"
	FormatXSD        = "XSD/1.0"
)

// Contract is what a system pins for one registry message: the schema
// version its default resolves to today, and that version's document, ready
// to vendor. Everything is taken from one export, so the pin and the bytes
// cannot disagree.
type Contract struct {
	Message string
	Group   string
	// Schema is the logical schema xid, /schemagroups/<g>/schemas/<s>.
	Schema string
	// SchemaID is the schema resource id, <s> in Schema.
	SchemaID string
	// SchemaVersion is the immutable version xid: the pin, and the value a
	// CloudEvent dataschema attribute refers to.
	SchemaVersion string
	Format        string
	// Document is the version's document, self-contained: a JSON Schema
	// that references other registry schemas is bundled (see Bundle).
	Document []byte
	Bundled  bool
	// Warnings are the deprecations a developer should see before pinning.
	Warnings []string
}

// ResolveContract pins message to version of its schema, or to the schema's
// default version when version is empty. A message the registry does not list
// is a *MessageNotFoundError; a version the schema does not have, a retired message
// or schema version, a message with no schema, and a document that cannot
// be made self-contained are failures naming what to fix.
func ResolveContract(doc *Export, message, version string, now time.Time) (*Contract, error) {
	msg, group, err := findMessage(doc, message)
	if err != nil {
		return nil, err
	}
	def := msg.DefaultMessage()
	if def == nil || def.DataSchemaXID == "" {
		return nil, fmt.Errorf("message %q has no schema in the registry\nadd dataschemaxid to the message in the registry before scaffolding against it", message)
	}
	if def.Deprecated.Retired(now) {
		return nil, fmt.Errorf("message %q was retired on %s%s", message, def.Deprecated.Removal.Format(time.DateOnly), alternativeHint(def.Deprecated))
	}
	gid, sid, ok := splitSchemaXID(def.DataSchemaXID)
	if !ok {
		return nil, &SchemaNotFoundError{XID: def.DataSchemaXID}
	}
	v, err := schemaVersion(doc, message, def.DataSchemaXID, version)
	if err != nil {
		return nil, err
	}
	if v.Deprecated.Retired(now) {
		return nil, fmt.Errorf("schema %s was retired on %s%s", v.XID, v.Deprecated.Removal.Format(time.DateOnly), alternativeHint(v.Deprecated))
	}
	c := &Contract{
		Message:       msg.ID,
		Group:         group.ID,
		Schema:        def.DataSchemaXID,
		SchemaID:      sid,
		SchemaVersion: v.XID,
		Format:        versionFormat(doc, gid, sid, v),
	}
	if def.Deprecated != nil {
		c.Warnings = append(c.Warnings, fmt.Sprintf("message %q is deprecated%s%s", message, removalNote(def.Deprecated), alternativeHint(def.Deprecated)))
	}
	if v.Deprecated != nil {
		c.Warnings = append(c.Warnings, fmt.Sprintf("schema %s is deprecated%s%s", v.XID, removalNote(v.Deprecated), alternativeHint(v.Deprecated)))
	}
	if c.Document, c.Bundled, err = contractDocument(doc, v, c.Format); err != nil {
		return nil, err
	}
	return c, nil
}

// schemaVersion is the version of the schema at xid a pin names, the default
// one when it names none.
func schemaVersion(doc *Export, message, xid, version string) (*Version, error) {
	if version == "" {
		return DefaultSchemaVersion(doc, xid)
	}
	var known []string
	for _, v := range SchemaVersions(doc, xid) {
		if v.VersionID == version {
			return &v, nil
		}
		known = append(known, v.VersionID)
	}
	return nil, fmt.Errorf("message %q has no schema version %s\nversions: %s", message, version, strings.Join(known, ", "))
}

// versionFormat is the version's format, else its schema's, else JSON
// Schema: the registry's default when schema.yaml names none.
func versionFormat(doc *Export, gid, sid string, v *Version) string {
	if v.Format != "" {
		return v.Format
	}
	if f := doc.SchemaGroups[gid].Schemas[sid].Format; f != "" {
		return f
	}
	return FormatJSONSchema
}

// contractDocument takes the version's document from the export and makes
// it self-contained. An XSD is vendored as the bytes the registry serves;
// one that imports other registry schemas is refused rather than vendored
// with imports that resolve only against the registry host.
func contractDocument(doc *Export, v *Version, format string) ([]byte, bool, error) {
	if format == FormatXSD {
		body, err := versionBytes(v)
		if err != nil {
			return nil, false, err
		}
		// A vendored XSD is one file: what it pulls in would be missing
		// beside it, however the location is written.
		refs, err := xsdReferences(body)
		if err != nil {
			return nil, false, fmt.Errorf("schema %s: %w", v.XID, err)
		}
		if len(refs) > 0 {
			return nil, false, fmt.Errorf("schema %s imports other schema documents (%s), which cannot be vendored yet\nfetch it from the registry by its Version URL instead", v.XID, strings.Join(refs, ", "))
		}
		return body, false, nil
	}
	body, err := versionBytes(v)
	if err != nil {
		return nil, false, err
	}
	out, bundled, err := Bundle(body, v.XID, func(xid string) ([]byte, error) {
		ref, err := schemaVersionByXID(doc, xid)
		if err != nil {
			return nil, err
		}
		return versionBytes(ref)
	})
	if err != nil {
		return nil, false, fmt.Errorf("bundle schema %s: %w", v.XID, err)
	}
	return out, bundled, nil
}

// versionBytes renders the document /export inlines for one version: JSON
// indented as a file a developer reads, anything else decoded from base64.
func versionBytes(v *Version) ([]byte, error) {
	switch {
	case len(v.Document) > 0:
		var out bytes.Buffer
		if err := json.Indent(&out, v.Document, "", "  "); err != nil {
			return nil, fmt.Errorf("schema %s: %w", v.XID, err)
		}
		out.WriteByte('\n')
		return out.Bytes(), nil
	case v.DocumentBase64 != "":
		body, err := base64.StdEncoding.DecodeString(v.DocumentBase64)
		if err != nil {
			return nil, fmt.Errorf("schema %s: decode schemabase64: %w", v.XID, err)
		}
		return body, nil
	}
	return nil, fmt.Errorf("the registry export carries no document for schema %s", v.XID)
}

// schemaVersionByXID finds /schemagroups/<g>/schemas/<s>/versions/<v>.
func schemaVersionByXID(doc *Export, xid string) (*Version, error) {
	rest, ok := strings.CutPrefix(xid, "/schemagroups/")
	parts := strings.Split(rest, "/")
	if !ok || len(parts) != 5 || parts[1] != "schemas" || parts[3] != "versions" {
		return nil, &SchemaNotFoundError{XID: xid}
	}
	v, ok := doc.SchemaGroups[parts[0]].Schemas[parts[2]].Versions[parts[4]]
	if !ok {
		return nil, &SchemaNotFoundError{XID: xid}
	}
	return &v, nil
}

func removalNote(d *Deprecation) string {
	if d.Removal == nil {
		return ""
	}
	return ", removal on " + d.Removal.Format(time.DateOnly)
}

func alternativeHint(d *Deprecation) string {
	if d.Alternative == "" {
		return ""
	}
	return "\nuse " + d.Alternative + " instead"
}
