package contracts

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Pin is what Vendor needs to pin one registry message: the lock entry's
// identity fields and the document to vendor. File and SHA256 are derived.
type Pin struct {
	Message       string
	Group         string
	Schema        string
	SchemaID      string
	SchemaVersion string
	Format        string
	Contract      string
	Document      []byte
}

// Outcome is what Vendor did to the lock.
type Outcome int

const (
	// Kept: the system already pins the message exactly so; nothing is
	// written.
	Kept Outcome = iota
	// Added: the message was not pinned before.
	Added
	// Moved: the message's pin was replaced, usually by a newer schema
	// version, and its document re-vendored.
	Moved
)

// Vendor pins a registry message in the contracts project dir: it writes the
// document and the lock entry. A message the system already pins is
// re-pinned to p: its entry is replaced and its document rewritten, and a
// document left at an old path is removed. A pin that already matches p is
// kept untouched.
func Vendor(dir string, p Pin) (Entry, Outcome, error) {
	lock, err := Load(dir)
	if err != nil {
		return Entry{}, Kept, err
	}
	entry := Entry{
		Message:       p.Message,
		Group:         p.Group,
		Schema:        p.Schema,
		SchemaVersion: p.SchemaVersion,
		Format:        p.Format,
		Contract:      p.Contract,
		File:          DocumentPath(p.Message, p.SchemaID, p.Format),
		SHA256:        digest(p.Document),
	}
	file := filepath.Join(dir, filepath.FromSlash(entry.File))
	existing, pinned := lock.Entry(p.Message)
	if pinned && existing == entry && vendored(file, entry.SHA256) {
		return existing, Kept, nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return Entry{}, Kept, err
	}
	if err := os.WriteFile(file, p.Document, 0o644); err != nil {
		return Entry{}, Kept, fmt.Errorf("vendor %s: %w", entry.SchemaVersion, err)
	}
	outcome := Added
	if pinned {
		outcome = Moved
		for i := range lock.Messages {
			if lock.Messages[i].Message == p.Message {
				lock.Messages[i] = entry
			}
		}
	} else {
		lock.Messages = append(lock.Messages, entry)
	}
	if err := lock.Save(dir); err != nil {
		return Entry{}, Kept, fmt.Errorf("write %s: %w", LockFileName, err)
	}
	if pinned && existing.File != entry.File {
		old := filepath.Join(dir, filepath.FromSlash(existing.File))
		if err := os.Remove(old); err != nil && !errors.Is(err, os.ErrNotExist) {
			return entry, outcome, fmt.Errorf("remove the previous document: %w", err)
		}
	}
	return entry, outcome, nil
}

// vendored reports whether file holds the document with digest sum.
func vendored(file, sum string) bool {
	b, err := os.ReadFile(file)
	return err == nil && digest(b) == sum
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
