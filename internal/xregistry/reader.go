package xregistry

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Reader reads one registry's content. Callers resolve messages and
// schemas against what it returns and never learn whether it came from a
// running registry or from a folder of its content: the two are the same
// document.
type Reader interface {
	// Export returns the whole registry document.
	Export(ctx context.Context) (*Export, error)

	// Source names where the content comes from, for messages: the
	// registry's URL or the content folder.
	Source() string

	// URL is where the entity at a root-relative xid is served, or "" when
	// the source serves nothing over HTTP.
	URL(xid string) string
}

var (
	_ Reader = (*Client)(nil)
	_ Reader = (*Document)(nil)
)

// Source is the registry's base URL.
func (c *Client) Source() string { return c.BaseURL() }

// URL joins the registry's base URL and xid.
func (c *Client) URL(xid string) string {
	return strings.TrimSuffix(c.BaseURL(), "/") + xid
}

// Document is an export document already at hand, such as the one a registry
// computes for content it does not serve yet.
type Document struct {
	source string
	load   func(context.Context) ([]byte, error)
}

// NewDocument reads the document load returns, and names it source in
// messages. Nothing is loaded until Export.
func NewDocument(source string, load func(context.Context) ([]byte, error)) *Document {
	return &Document{source: source, load: load}
}

// Export loads and decodes the document on every call.
func (d *Document) Export(ctx context.Context) (*Export, error) {
	data, err := d.load(ctx)
	if err != nil {
		return nil, err
	}
	var doc Export
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse xRegistry export of %s: %w", d.source, err)
	}
	return &doc, nil
}

// Source names the document.
func (d *Document) Source() string { return d.source }

// URL is always empty: the document is served nowhere.
func (d *Document) URL(string) string { return "" }
