package xregistry

import (
	"encoding/json"
	"time"
)

// The served subset of the xRegistry 1.0-rc2x document model, decoded from
// GET /export. The registry is API-only and read-only (the service refuses
// filtering, inlining, and pagination), so the whole model arrives in one
// document and all resolution joins happen in memory against it.
//
// /export is the doc view: references are root-relative xids, collection
// urls and counts are absent, and for hasdocument resources the default
// Version's attributes are NOT repeated on the Resource. For messages —
// maxversions: 1 — every attribute therefore lives on the single implicit
// version, never on the message resource itself. Schemas, by contrast, are
// multi-version resources whose versions each carry isdefault.

// Export is the whole registry document from GET /export. The three
// collections are top-level group collections; an absent collection decodes
// as an empty map, so a caller never nil-checks.
type Export struct {
	SpecVersion   string                  `json:"specversion"`
	RegistryID    string                  `json:"registryid"`
	MessageGroups map[string]MessageGroup `json:"messagegroups"`
	Endpoints     map[string]Endpoint     `json:"endpoints"`
	SchemaGroups  map[string]SchemaGroup  `json:"schemagroups"`
}

// MessageGroup is one xRegistry message group carrying its message
// collection. The registry guarantees every published group is referenced
// by at least one channelled endpoint.
type MessageGroup struct {
	ID       string             `json:"messagegroupid"`
	Name     string             `json:"name,omitempty"`
	Messages map[string]Message `json:"messages"`
}

// Message is one message definition in the doc view. Definition attributes
// (envelope metadata, dataschemaxid) live on the single implicit version
// under Versions.
type Message struct {
	ID       string                     `json:"messageid"`
	Versions map[string]*MessageVersion `json:"versions"`
}

// MessageVersion is one version of a message definition. Messages have
// exactly one implicit version (versionid "1") carrying the definition.
type MessageVersion struct {
	VersionID        string                 `json:"versionid"`
	IsDefault        bool                   `json:"isdefault"`
	Envelope         string                 `json:"envelope,omitempty"`
	Description      string                 `json:"description,omitempty"`
	Labels           map[string]string      `json:"labels,omitempty"`
	EnvelopeMetadata map[string]CEAttribute `json:"envelopemetadata,omitempty"`
	DataSchemaFormat string                 `json:"dataschemaformat,omitempty"`
	DataSchemaXID    string                 `json:"dataschemaxid,omitempty"`
	DataContentType  string                 `json:"datacontenttype,omitempty"`
	Deprecated       *Deprecation           `json:"deprecated,omitempty"`
}

// CEAttribute is one envelope metadata attribute. The registry constrains
// some attributes with a constant value; a message's CloudEvents type is
// the value of its `type` attribute.
type CEAttribute struct {
	Value       any    `json:"value"`
	Type        string `json:"type,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Description string `json:"description,omitempty"`
}

// Endpoint is one registry endpoint: a role, the channel the endpoint
// speaks on, and the message groups allowed on it. Channel is
// <pubsub>/<topic>; the split helper in resolve.go owns the format.
type Endpoint struct {
	ID            string   `json:"endpointid"`
	Name          string   `json:"name,omitempty"`
	Usage         []string `json:"usage,omitempty"`
	Channel       string   `json:"channel,omitempty"`
	MessageGroups []string `json:"messagegroups,omitempty"`
}

// SchemaGroup is one schema group carrying schema resources.
type SchemaGroup struct {
	ID      string            `json:"schemagroupid"`
	Name    string            `json:"name,omitempty"`
	Schemas map[string]Schema `json:"schemas"`
}

// Schema is one schema resource. Versions carry isdefault; the default
// version URL is the immutable pin a CloudEvent dataschema references.
type Schema struct {
	ID       string             `json:"schemaid"`
	Format   string             `json:"format,omitempty"`
	Versions map[string]Version `json:"versions"`
}

// Version is one immutable schema version. XID is root-relative; the
// pinned URL is the base URL joined with it.
//
// /export inlines the version's document: a JSON document as Document, any
// other (an XSD) as DocumentBase64, the bytes its Version URL serves.
type Version struct {
	VersionID      string          `json:"versionid"`
	XID            string          `json:"xid,omitempty"`
	IsDefault      bool            `json:"isdefault"`
	Format         string          `json:"format,omitempty"`
	ContentType    string          `json:"contenttype,omitempty"`
	Deprecated     *Deprecation    `json:"deprecated,omitempty"`
	Document       json.RawMessage `json:"schema,omitempty"`
	DocumentBase64 string          `json:"schemabase64,omitempty"`
}

// Deprecation is the registry's deprecated attribute on a message or a
// schema version. The registry never deletes a published version, so one
// past its removal date is retired, not gone.
type Deprecation struct {
	Effective   *time.Time `json:"effective,omitempty"`
	Removal     *time.Time `json:"removal,omitempty"`
	Alternative string     `json:"alternative,omitempty"`
}

// Retired reports whether the removal date has passed at now. A
// deprecation without a removal date never retires.
func (d *Deprecation) Retired(now time.Time) bool {
	return d != nil && d.Removal != nil && !now.Before(*d.Removal)
}
