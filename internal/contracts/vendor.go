package contracts

import (
	"crypto/sha256"
	"encoding/hex"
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

// Vendor pins a registry message in the contracts project dir: it writes the
// document and adds the lock entry. A message the system already pins keeps
// its pin — a second component never moves it — and Vendor returns the
// existing entry with added false.
func Vendor(dir string, p Pin) (entry Entry, added bool, err error) {
	lock, err := Load(dir)
	if err != nil {
		return Entry{}, false, err
	}
	if existing, ok := lock.Entry(p.Message); ok {
		return existing, false, nil
	}
	entry = Entry{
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
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return Entry{}, false, err
	}
	if err := os.WriteFile(file, p.Document, 0o644); err != nil {
		return Entry{}, false, fmt.Errorf("vendor %s: %w", entry.SchemaVersion, err)
	}
	lock.Messages = append(lock.Messages, entry)
	if err := lock.Save(dir); err != nil {
		return Entry{}, false, fmt.Errorf("write %s: %w", LockFileName, err)
	}
	return entry, true, nil
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
