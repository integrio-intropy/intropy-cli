package xregistry

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Reader reads one registry's content. Callers resolve messages and
// schemas against what it returns and never learn whether it came from a
// running registry or from a file a registry build wrote: the two are the
// same document.
type Reader interface {
	// Export returns the whole registry document.
	Export(ctx context.Context) (*Export, error)

	// Source names where the content comes from, for messages: the
	// registry's URL or the export file's path.
	Source() string

	// URL is where the entity at a root-relative xid is served, or "" when
	// the source serves nothing over HTTP.
	URL(xid string) string
}

var (
	_ Reader = (*Client)(nil)
	_ Reader = (*File)(nil)
)

// Source is the registry's base URL.
func (c *Client) Source() string { return c.BaseURL() }

// URL joins the registry's base URL and xid.
func (c *Client) URL(xid string) string {
	return strings.TrimSuffix(c.BaseURL(), "/") + xid
}

// File reads the export document a registry build writes (Pinakes'
// export.json), so a registry's content is read without a running registry:
// in CI, offline, or from a branch whose content is not served yet.
type File struct {
	path string
}

// NewFile reads the export document at path. Nothing is read until Export.
func NewFile(path string) *File { return &File{path: path} }

// Export reads and decodes the file on every call: a rebuilt export is
// read as it is now.
func (f *File) Export(context.Context) (*Export, error) {
	data, err := os.ReadFile(f.path)
	if err != nil {
		return nil, fmt.Errorf("read xRegistry export: %w", err)
	}
	var doc Export
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse xRegistry export %s: %w", f.path, err)
	}
	return &doc, nil
}

// Source is the file's path.
func (f *File) Source() string { return f.path }

// URL is always empty: a file serves nothing over HTTP.
func (f *File) URL(string) string { return "" }
