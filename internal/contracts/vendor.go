package contracts

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Pin is what it takes to pin one registry message: the lock entry's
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

// Outcome is what a change does to one pin.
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

// Entry is the lock entry that pins p.
func (p Pin) Entry() Entry {
	return Entry{
		Message:       p.Message,
		Group:         p.Group,
		Schema:        p.Schema,
		SchemaVersion: p.SchemaVersion,
		Format:        p.Format,
		Contract:      p.Contract,
		File:          DocumentPath(p.Message, p.SchemaID, p.Format),
		SHA256:        digest(p.Document),
	}
}

// Result is what a change does to one message's pin. Previous is the zero
// Entry for a message that was not pinned.
type Result struct {
	Entry    Entry
	Previous Entry
	Outcome  Outcome
}

// Change is a set of pins worked out against a contracts project and not
// written yet, so a caller can check what depends on them first.
type Change struct {
	Results []Result

	dir  string
	lock *Lock
	pins []Pin
}

// Plan works out pinning pins in the contracts project dir. A message the
// system already pins is re-pinned: its entry is replaced and its document
// rewritten. A pin that already matches is kept untouched.
func Plan(dir string, pins ...Pin) (*Change, error) {
	lock, err := Load(dir)
	if err != nil {
		return nil, err
	}
	c := &Change{dir: dir, lock: lock, pins: pins}
	for _, p := range pins {
		entry := p.Entry()
		previous, pinned := lock.Entry(p.Message)
		r := Result{Entry: entry, Previous: previous, Outcome: Added}
		switch {
		case pinned && previous == entry && vendored(filepath.Join(dir, filepath.FromSlash(entry.File)), entry.SHA256):
			r.Outcome = Kept
		case pinned:
			r.Outcome = Moved
			for i := range lock.Messages {
				if lock.Messages[i].Message == p.Message {
					lock.Messages[i] = entry
				}
			}
		default:
			lock.Messages = append(lock.Messages, entry)
		}
		c.Results = append(c.Results, r)
	}
	return c, nil
}

// Lock is the system's pins as they are once the change is written.
func (c *Change) Lock() *Lock { return c.lock }

// Write writes the documents, then the lock, then removes documents left at
// an old path. A change that only keeps pins writes nothing.
func (c *Change) Write() error {
	changed := false
	for i, r := range c.Results {
		if r.Outcome == Kept {
			continue
		}
		changed = true
		file := filepath.Join(c.dir, filepath.FromSlash(r.Entry.File))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(file, c.pins[i].Document, 0o644); err != nil {
			return fmt.Errorf("vendor %s: %w", r.Entry.SchemaVersion, err)
		}
	}
	if !changed {
		return nil
	}
	if err := c.lock.Save(c.dir); err != nil {
		return fmt.Errorf("write %s: %w", LockFileName, err)
	}
	for _, r := range c.Results {
		if r.Outcome != Moved || r.Previous.File == r.Entry.File {
			continue
		}
		old := filepath.Join(c.dir, filepath.FromSlash(r.Previous.File))
		if err := os.Remove(old); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove the previous document: %w", err)
		}
	}
	return nil
}

// Vendor plans and writes one pin.
func Vendor(dir string, p Pin) (Entry, Outcome, error) {
	c, err := Plan(dir, p)
	if err != nil {
		return Entry{}, Kept, err
	}
	return c.Results[0].Entry, c.Results[0].Outcome, c.Write()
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
