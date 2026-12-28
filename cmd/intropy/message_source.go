package main

// The registry half of the message commands: parse the export document
// into the shared MessageEntry shape. All joins happen in memory against
// one GET /export — the registry declares filtering and per-entity reverse
// lookups out of scope, so there is nothing smaller to fetch.

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/integrio-intropy/intropy-cli/internal/xregistry"
)

const (
	messageSourceRegistry  = "registry"
	messageSourceWorkspace = "workspace"
)

// registryMessages reads the export into entries, optionally narrowed to
// one group. Resolution failures that block wiring (an ambiguous or
// unreachable subscription channel) do not block listing: the table shows
// the channels it can see.
func registryMessages(ctx context.Context, reader xregistry.Reader, group string) ([]MessageEntry, error) {
	doc, err := reader.Export(ctx)
	if err != nil {
		return nil, err
	}

	ids := make([]string, 0, len(doc.MessageGroups))
	for id := range doc.MessageGroups {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	var out []MessageEntry
	for _, gid := range ids {
		g := doc.MessageGroups[gid]
		if group != "" && gid != group {
			continue
		}
		for _, mid := range sortedMessageIDs(g) {
			m := g.Messages[mid]
			def := m.DefaultMessage()
			if def == nil {
				continue
			}
			out = append(out, registryEntry(doc, reader, gid, m.ID, def))
		}
	}
	return out, nil
}

// registryMessage finds exactly one message by reference — bare message id
// or /messagegroups/<gid>/messages/<mid> xid — for `message show`.
func registryMessage(ctx context.Context, reader xregistry.Reader, ref string) (*MessageEntry, error) {
	doc, err := reader.Export(ctx)
	if err != nil {
		return nil, err
	}
	msg, group, err := xregistry.FindMessage(doc, ref)
	if err != nil {
		return nil, err
	}
	def := msg.DefaultMessage()
	if def == nil {
		return nil, fmt.Errorf("message %q in group %s carries no definition attributes", ref, group.ID)
	}
	e := registryEntry(doc, reader, group.ID, msg.ID, def)
	return &e, nil
}

// registryEntry is one registry message in the shared shape.
func registryEntry(doc *xregistry.Export, reader xregistry.Reader, gid, mid string, def *xregistry.MessageVersion) MessageEntry {
	e := MessageEntry{
		Message:      mid,
		Source:       messageSourceRegistry,
		Registry:     reader.Source(),
		Group:        gid,
		Description:  def.Description,
		Type:         envelopeType(def),
		Labels:       def.Labels,
		Envelope:     def.Envelope,
		Channels:     producerChannels(doc, gid),
		Format:       def.DataSchemaFormat,
		Deprecated:   def.Deprecated,
		EnvelopeMeta: envelopeMetadata(def),
	}
	if def.DataSchemaXID != "" {
		e.DataSchema = def.DataSchemaXID
		e.DataSchemaName = schemaName(def.DataSchemaXID)
		if v, err := xregistry.DefaultSchemaVersion(doc, def.DataSchemaXID); err == nil {
			e.DataSchemaURL = reader.URL(v.XID)
			if v.Format != "" {
				e.Format = v.Format
			}
		}
		for _, v := range xregistry.SchemaVersions(doc, def.DataSchemaXID) {
			e.Versions = append(e.Versions, schemaVersionEntry{Version: v.VersionID, Default: v.IsDefault, Deprecated: v.Deprecated})
		}
	}
	return e
}

func sortedMessageIDs(g xregistry.MessageGroup) []string {
	ids := make([]string, 0, len(g.Messages))
	for id := range g.Messages {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// producerChannels lists the producer endpoints' channels for one group,
// split-validated and rendered as <pubsub>/<topic>. A malformed channel is
// skipped here: listing must show what is resolvable, and assembly or
// --subscribes is the surface that reports the malformed endpoint.
func producerChannels(doc *xregistry.Export, groupID string) []string {
	want := "/messagegroups/" + groupID
	var out []string
	for _, e := range doc.Endpoints {
		if !usageHas(e.Usage, "producer") || !usageHas(e.MessageGroups, want) {
			continue
		}
		if pubsub, topic, err := xregistry.SplitChannel(e.Channel); err == nil {
			out = append(out, pubsub+"/"+topic)
		}
	}
	sort.Strings(out)
	return out
}

func usageHas(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// envelopeType extracts the CloudEvents type from the envelope metadata.
func envelopeType(def *xregistry.MessageVersion) string {
	if attr, ok := def.EnvelopeMetadata["type"]; ok {
		if s, ok := attr.Value.(string); ok {
			return s
		}
	}
	return ""
}

// envelopeMetadata renders the envelope attributes sorted by name so the
// JSON document is stable across exports.
func envelopeMetadata(def *xregistry.MessageVersion) []kvHolder {
	names := make([]string, 0, len(def.EnvelopeMetadata))
	for n := range def.EnvelopeMetadata {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]kvHolder, 0, len(names))
	for _, n := range names {
		a := def.EnvelopeMetadata[n]
		kv := kvHolder{Name: n, Required: a.Required}
		if s, ok := a.Value.(string); ok {
			kv.Value = s
		} else if a.Value != nil {
			kv.Value = fmt.Sprint(a.Value)
		}
		out = append(out, kv)
	}
	return out
}

// schemaName renders the schema xid's resource tail for the table column.
func schemaName(xid string) string {
	if i := strings.LastIndex(xid, "/schemas/"); i >= 0 {
		rest := xid[i+len("/schemas/"):]
		if j := strings.Index(rest, "/"); j >= 0 {
			return rest[:j]
		}
		return rest
	}
	return xid
}
