package xregistry

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// FindMessage locates one message by reference — a bare message id
// (unique across groups) or a full /messagegroups/<gid>/messages/<mid>
// xid — and returns it with its group. Exported for display surfaces; the
// ambiguity and not-found failures are the typed errors.
func FindMessage(doc *Export, ref string) (*Message, *MessageGroup, error) {
	return findMessage(doc, ref)
}

func findMessage(doc *Export, ref string) (*Message, *MessageGroup, error) {
	if ref == "" {
		return nil, nil, fmt.Errorf("message reference is empty")
	}
	if xid, ok := strings.CutPrefix(ref, "/messagegroups/"); ok {
		gid, mid, ok := strings.Cut(xid, "/messages/")
		if !ok || gid == "" || mid == "" {
			return nil, nil, fmt.Errorf("message reference %q is not a message id or /messagegroups/<gid>/messages/<mid> xid", ref)
		}
		g, ok := doc.MessageGroups[gid]
		if !ok {
			return nil, nil, &MessageNotFoundError{Ref: ref}
		}
		m, ok := g.Messages[mid]
		if !ok {
			return nil, nil, &MessageNotFoundError{Ref: ref}
		}
		return &m, &g, nil
	}

	var found *Message
	var group *MessageGroup
	for i := range doc.MessageGroups {
		g := doc.MessageGroups[i]
		if m, ok := g.Messages[ref]; ok {
			if found != nil {
				xids := messageGroupXIDs(doc, ref)
				return nil, nil, fmt.Errorf("message reference %q is ambiguous: declared in groups %s", ref, strings.Join(xids, ", "))
			}
			mCopy, gCopy := m, g
			found, group = &mCopy, &gCopy
		}
	}
	if found == nil {
		return nil, nil, &MessageNotFoundError{Ref: ref}
	}
	return found, group, nil
}

// messageGroupXIDs names the groups carrying ref, for the ambiguity error.
func messageGroupXIDs(doc *Export, ref string) []string {
	var out []string
	for _, g := range doc.MessageGroups {
		if _, ok := g.Messages[ref]; ok {
			out = append(out, "/messagegroups/"+g.ID)
		}
	}
	sort.Strings(out)
	return out
}

// SplitChannel splits an endpoint channel into its pub/sub component and
// topic halves. The format belongs to the registry's conformance suite;
// this validates and fails naming the endpoint rather than accepting a
// half-parsed channel.
func SplitChannel(channel string) (pubsub, topic string, err error) {
	pubsub, topic, ok := strings.Cut(channel, "/")
	if !ok || strings.TrimSpace(pubsub) == "" || strings.TrimSpace(topic) == "" {
		return "", "", fmt.Errorf("channel %q is not <pubsub>/<topic>", channel)
	}
	return pubsub, topic, nil
}

// DefaultSchemaVersion returns the default version of the schema at a
// logical schema xid. Its XID is the immutable form a CloudEvent dataschema
// references.
func DefaultSchemaVersion(doc *Export, xid string) (*Version, error) {
	gid, sid, ok := splitSchemaXID(xid)
	if !ok {
		return nil, &SchemaNotFoundError{XID: xid}
	}
	s, ok := doc.SchemaGroups[gid].Schemas[sid]
	if !ok {
		return nil, &SchemaNotFoundError{XID: xid}
	}
	for _, v := range s.Versions {
		if v.IsDefault {
			return &v, nil
		}
	}
	return nil, &SchemaNotFoundError{XID: xid}
}

// splitSchemaXID parses /schemagroups/<gid>/schemas/<sid>.
func splitSchemaXID(xid string) (gid, sid string, ok bool) {
	rest, ok := strings.CutPrefix(xid, "/schemagroups/")
	if !ok {
		return "", "", false
	}
	gid, sid, ok = strings.Cut(rest, "/schemas/")
	if !ok || gid == "" || sid == "" {
		return "", "", false
	}
	return gid, sid, true
}

// SchemaVersions lists the versions of the schema at xid, numbers in order. An xid that names no schema has none.
func SchemaVersions(doc *Export, xid string) []Version {
	gid, sid, ok := splitSchemaXID(xid)
	if !ok {
		return nil
	}
	schema := doc.SchemaGroups[gid].Schemas[sid]
	return slices.SortedFunc(maps.Values(schema.Versions), func(a, b Version) int {
		x, xerr := strconv.Atoi(a.VersionID)
		y, yerr := strconv.Atoi(b.VersionID)
		if xerr == nil && yerr == nil {
			return cmp.Compare(x, y)
		}
		return cmp.Compare(a.VersionID, b.VersionID)
	})
}
