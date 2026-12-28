package main

// Pinning registry messages, shared by `int create`, where a pin follows from
// a component using a message, and `sys update --message`, which moves one.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/integrio-intropy/intropy-cli/internal/contracts"
	"github.com/integrio-intropy/intropy-cli/internal/template"
	"github.com/integrio-intropy/intropy-cli/internal/xregistry"
)

// messageRef is a message as a flag names it: <message>, or
// <message>@<version> for one version of its schema.
type messageRef struct {
	name, version string
}

func parseMessageRef(flag, value string) (messageRef, error) {
	name, version, versioned := strings.Cut(value, "@")
	if name == "" || strings.Contains(name, "/") || versioned && version == "" {
		return messageRef{}, newUsageErrorf("invalid %s %q (want <message> or <message>@<version>)", flag, value)
	}
	return messageRef{name: name, version: version}, nil
}

// contractName is the shape of a payload type name: a C# identifier without
// underscores, as the templates write them.
var contractName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*$`)

// pinSource is the registry a command pins from, read at most once and only
// when a message needs it.
type pinSource struct {
	open   func() (xregistry.Reader, error)
	reader xregistry.Reader
	doc    *xregistry.Export
}

func newPinSource(flagPath, flagURL string) *pinSource {
	return &pinSource{open: func() (xregistry.Reader, error) { return registryReader(flagPath, flagURL) }}
}

func (s *pinSource) export(ctx context.Context) (*xregistry.Export, error) {
	if s.doc != nil {
		return s.doc, nil
	}
	reader, err := s.open()
	if err != nil {
		return nil, err
	}
	doc, err := reader.Export(ctx)
	if err != nil {
		return nil, err
	}
	s.reader, s.doc = reader, doc
	return doc, nil
}

// resolve is the pin for ref with contract as its payload type. A message the
// registry does not hold is a *xregistry.MessageNotFoundError.
func (s *pinSource) resolve(ctx context.Context, stderr io.Writer, ref messageRef, contract string, now time.Time) (contracts.Pin, error) {
	doc, err := s.export(ctx)
	if err != nil {
		return contracts.Pin{}, err
	}
	c, err := xregistry.ResolveContract(doc, ref.name, ref.version, now)
	if err != nil {
		return contracts.Pin{}, err
	}
	for _, w := range c.Warnings {
		fmt.Fprintf(stderr, "warning: %s\n", w)
	}
	return contracts.Pin{
		Message:       c.Message,
		Group:         c.Group,
		Schema:        c.Schema,
		SchemaID:      c.SchemaID,
		SchemaVersion: c.SchemaVersion,
		Format:        c.Format,
		Contract:      contract,
		Document:      c.Document,
	}, nil
}

// notFound says a message is not in the registry, and names its near misses.
func (s *pinSource) notFound(message string) string {
	out := fmt.Sprintf("message %s not found in %s", message, s.reader.Source())
	if similar := xregistry.SimilarMessages(s.doc, message, 3); len(similar) > 0 {
		out += "\nclosest: " + strings.Join(similar, ", ")
	}
	return out
}

// warnUnpublished says pins came from a content folder: the registry may not
// serve them yet, and nothing in the lock tells.
func warnUnpublished(stderr io.Writer, folder string) {
	if folder != "" {
		fmt.Fprintf(stderr, "warning: pinned from %s, which may hold versions the registry does not serve yet\n", folder)
	}
}

// reportPins prints what a written change did to the pins of project.
func reportPins(stderr io.Writer, project string, results []contracts.Result) {
	for _, r := range results {
		e, was := r.Entry, r.Previous
		switch {
		case r.Outcome == contracts.Kept:
			fmt.Fprintf(stderr, "%s is already pinned @ %s\n", e.Message, e.SchemaVersion)
			continue
		case r.Outcome == contracts.Added:
			fmt.Fprintf(stderr, "pinned %s @ %s\n", e.Message, e.SchemaVersion)
		case was.SchemaVersion == e.SchemaVersion:
			fmt.Fprintf(stderr, "restored %s @ %s\n", e.Message, e.SchemaVersion)
		default:
			fmt.Fprintf(stderr, "re-pinned %s @ %s (was %s)\n", e.Message, e.SchemaVersion, was.SchemaVersion)
		}
		fmt.Fprintf(stderr, "stored %s\n", relToWorkdir(filepath.Join(project, filepath.FromSlash(e.File))))
	}
}

// declaredMessage finds a message a component of the system publishes or
// subscribes to, and the payload type it records. An unreadable record
// declares nothing here; assembly is where it is reported.
func declaredMessage(systemDir, message string) (contract string, declared bool) {
	for _, m := range workspaceMessages(systemDir, func(error) {}) {
		if m.Message == message {
			return m.Contract, true
		}
	}
	entries, _ := template.ListScaffolds(systemDir)
	for _, e := range entries {
		if e.BlockKind != template.BlockKindLoader {
			continue
		}
		routes, err := template.ReadRoutes(e)
		if err != nil {
			continue
		}
		for _, r := range routes {
			if r.Message != message {
				continue
			}
			// The record's payload type types its subscribes message only.
			if s, err := template.ReadSubscribesMessage(e); err == nil && s == message {
				return recordedContract(e.Values, message), true
			}
			return template.PascalCase(message), true
		}
	}
	return "", false
}

// asNotFound reports whether err is a message the registry does not hold.
func asNotFound(err error) bool {
	var notFound *xregistry.MessageNotFoundError
	return errors.As(err, &notFound)
}
