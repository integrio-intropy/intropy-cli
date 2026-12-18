// Package contracts owns a system's pins on registry messages: the lock
// file and the vendored schema documents in the system's shared contracts
// project. A system pins each registry message once, because every
// component of the system compiles against the same contracts project.
//
// The package is filesystem only. It never reads the registry (that is
// internal/xregistry) or a scaffold record (internal/template), so a build,
// `sys create` and any other offline reader can use it.
package contracts

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// LockFileName is the lock file's name inside the contracts project.
const LockFileName = "contracts.lock.json"

// LockVersion is the lock file format this package reads and writes.
const LockVersion = 1

// schemasDir holds the vendored documents, one folder per message.
const schemasDir = "schemas"

// Lock is one system's pins, as contracts.lock.json stores them.
type Lock struct {
	LockVersion int     `json:"lockVersion"`
	Messages    []Entry `json:"messages"`
}

// Entry pins one registry message. SchemaVersion is the immutable version
// xid: registry-relative, so one lock works against any environment's
// registry. Contract is the payload type name the build generates; File is
// the vendored document, relative to the contracts project.
type Entry struct {
	Message       string `json:"message"`
	Group         string `json:"group"`
	Schema        string `json:"schema"`
	SchemaVersion string `json:"schemaVersion"`
	Format        string `json:"format"`
	Contract      string `json:"contract"`
	File          string `json:"file"`
	SHA256        string `json:"sha256"`
}

// Load reads the lock in the contracts project dir. A project without a
// lock file pins nothing and loads as an empty lock, so every reader treats
// "no registry messages" and "no lock" alike.
func Load(dir string) (*Lock, error) {
	p := filepath.Join(dir, LockFileName)
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return &Lock{LockVersion: LockVersion}, nil
	}
	if err != nil {
		return nil, err
	}
	var l Lock
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	if l.LockVersion != LockVersion {
		return nil, fmt.Errorf("%s: lockVersion is %d, this intropy reads %d\nupgrade intropy", p, l.LockVersion, LockVersion)
	}
	seen := map[string]bool{}
	for i, e := range l.Messages {
		if e.Message == "" || e.SchemaVersion == "" || e.Contract == "" || e.File == "" {
			return nil, fmt.Errorf("%s: messages[%d] needs message, schemaVersion, contract and file", p, i)
		}
		if seen[e.Message] {
			return nil, fmt.Errorf("%s: message %q is pinned twice", p, e.Message)
		}
		seen[e.Message] = true
	}
	return &l, nil
}

// Entry returns the pin for message, if the system has one.
func (l *Lock) Entry(message string) (Entry, bool) {
	for _, e := range l.Messages {
		if e.Message == message {
			return e, true
		}
	}
	return Entry{}, false
}

// Save writes the lock into dir, entries sorted by message so the file
// diffs by the pin that changed.
func (l *Lock) Save(dir string) error {
	sort.Slice(l.Messages, func(i, j int) bool { return l.Messages[i].Message < l.Messages[j].Message })
	if l.Messages == nil {
		l.Messages = []Entry{}
	}
	l.LockVersion = LockVersion
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, LockFileName), append(data, '\n'), 0o644)
}

// DocumentPath is where the vendored document of a message's schema lives,
// relative to the contracts project: one folder per message, the file named
// after the schema resource with the format's extension.
func DocumentPath(message, schemaID, format string) string {
	return path.Join(schemasDir, message, schemaID+documentExt(format))
}

func documentExt(format string) string {
	if strings.HasPrefix(format, "XSD/") {
		return ".xsd"
	}
	return ".schema.json"
}

// PinsOnly reports whether dir holds nothing but pins: the lock file and
// the vendored documents `message add` writes before the system's
// contracts project is scaffolded. The project's template may render
// around such a folder, since it produces neither.
func PinsOnly(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return false
	}
	for _, e := range entries {
		switch {
		case e.Name() == LockFileName && !e.IsDir():
		case e.Name() == schemasDir && e.IsDir():
		default:
			return false
		}
	}
	return true
}
