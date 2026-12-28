// Package authoring changes the content of a message registry: the folder of
// files, in git, that a registry serves.
//
// The registry owns the content format and its rules, so this package holds
// neither. It sends the content with the change to the registry's authoring
// endpoint, which answers with the files to write or with what it refuses,
// and writes the files to the working tree. The endpoint stores nothing;
// publishing stays a commit, a review and a merge.
package authoring

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/integrio-intropy/intropy-cli/internal/registryauth"
)

// Operations of the endpoint.
const (
	OpCreate    = "create"
	OpVersion   = "version"
	OpDeprecate = "deprecate"
	OpCheck     = "check"
	OpExport    = "export"
)

// Reasons a change is refused for, where a command has something to add.
const (
	ReasonExists   = "exists"
	ReasonBreaking = "breaking"
)

// Files is registry content: path relative to the content folder, with
// forward slashes, to bytes.
type Files map[string][]byte

// Request is one change to the content in Files.
type Request struct {
	Operation string `json:"operation"`
	Files     Files  `json:"files"`
	// Base is the published content OpCheck compares with; nil skips the
	// comparison.
	Base Files `json:"base,omitempty"`

	Message       string            `json:"message,omitempty"`
	Group         string            `json:"group,omitempty"`
	Schema        []byte            `json:"schema,omitempty"`
	SchemaGroup   string            `json:"schemaGroup,omitempty"`
	SchemaID      string            `json:"schemaId,omitempty"`
	Description   string            `json:"description,omitempty"`
	Labels        map[string]string `json:"labels,omitempty"`
	Require       []string          `json:"require,omitempty"`
	Replaces      string            `json:"replaces,omitempty"`
	SchemaVersion string            `json:"schemaVersion,omitempty"`
	Deprecation   *Deprecation      `json:"deprecation,omitempty"`
}

// Deprecation is what OpDeprecate sets, and OpCreate on the replaced message.
type Deprecation struct {
	Effective   *time.Time `json:"effective,omitempty"`
	Removal     *time.Time `json:"removal,omitempty"`
	Alternative string     `json:"alternative,omitempty"`
	Docs        string     `json:"docs,omitempty"`
}

// Issue is one finding of the registry's build.
type Issue struct {
	Level   string `json:"level"`
	File    string `json:"file"`
	Message string `json:"message"`
}

// IsError reports whether a registry refuses content with this issue.
func (i Issue) IsError() bool { return i.Level == "error" }

// Published is the comparison with the published versions.
type Published struct {
	Checked    int      `json:"checked"`
	Violations []string `json:"violations"`
	Warnings   []string `json:"warnings"`
}

// Result answers an accepted request.
type Result struct {
	// Files are the files to write, whole.
	Files Files `json:"files"`
	// Schema and Version are the xids of the schema and the schema version
	// the change concerns, Default that of the schema's default version.
	Schema    string          `json:"schema"`
	Version   string          `json:"version"`
	Default   string          `json:"default"`
	Issues    []Issue         `json:"issues"`
	Published *Published      `json:"published"`
	Export    json.RawMessage `json:"export"`
}

// RefusedError is a change the registry's rules do not allow.
type RefusedError struct {
	Reason string  `json:"reason"`
	Title  string  `json:"title"`
	Issues []Issue `json:"issues"`
}

func (e *RefusedError) Error() string {
	var b strings.Builder
	b.WriteString(e.Title)
	for _, i := range e.Issues {
		b.WriteString("\n" + i.File + ": " + i.Message)
	}
	return b.String()
}

// ErrUnsupported is a registry without the authoring endpoint.
var ErrUnsupported = errors.New("the registry does not offer authoring")

// Client speaks to one registry's authoring endpoint.
type Client struct {
	registry   string
	token      func(context.Context) (string, error)
	endpoint   string
	httpClient *http.Client
	userAgent  string
}

const (
	endpointPath = "authoring"
	// timeout covers a build of the whole content, and the queue before it.
	timeout      = 60 * time.Second
	maxBodyBytes = 64 << 20
)

// New builds a Client for the registry at baseURL. token returns the bearer
// token for a request, or "" for none; nil sends none.
func New(baseURL, userAgent string, token func(context.Context) (string, error)) (*Client, error) {
	u, err := url.Parse(strings.TrimSuffix(baseURL, "/"))
	if err != nil {
		return nil, fmt.Errorf("parse registry URL %q: %w", baseURL, err)
	}
	if !u.IsAbs() {
		return nil, fmt.Errorf("registry URL %q is not absolute", baseURL)
	}
	return &Client{
		registry:  baseURL,
		token:     token,
		endpoint:  u.JoinPath(endpointPath).String(),
		userAgent: userAgent,
		httpClient: &http.Client{
			Timeout: timeout,
			// The body is a registry's unpublished content: it goes to the
			// configured registry and nowhere that points to.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// Do sends one request. A change the registry refuses is a *RefusedError.
func (c *Client) Do(ctx context.Context, r Request) (*Result, error) {
	body, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}
	if c.token != nil {
		token, err := c.token(ctx)
		if err != nil {
			return nil, fmt.Errorf("POST %s: %w", c.endpoint, err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("POST %s: %w", c.endpoint, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", c.endpoint, err)
	}
	switch resp.StatusCode {
	case http.StatusOK:
		var out Result
		if err := json.Unmarshal(data, &out); err != nil {
			return nil, fmt.Errorf("parse the answer of %s: %w", c.endpoint, err)
		}
		return &out, nil
	case http.StatusUnprocessableEntity:
		var refused RefusedError
		if err := json.Unmarshal(data, &refused); err == nil && refused.Title != "" {
			return nil, &refused
		}
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		// A registry without the endpoint refuses the write like any other.
		return nil, fmt.Errorf("POST %s: %w\nit takes a Pinakes registry with authoring turned on", c.endpoint, ErrUnsupported)
	}
	var problem struct {
		Title string `json:"title"`
	}
	_ = json.Unmarshal(data, &problem)
	return nil, fmt.Errorf("POST %s: registry returned %s: %s%s", c.endpoint, resp.Status, problem.Title, registryauth.Rejected(resp.StatusCode, c.registry))
}
