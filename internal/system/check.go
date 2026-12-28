package system

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/integrio-intropy/intropy-cli/internal/command"
	"github.com/integrio-intropy/intropy-cli/internal/contracts"
	"github.com/integrio-intropy/intropy-cli/internal/template"
	"github.com/integrio-intropy/intropy-cli/internal/topology"
)

// CheckOptions configures Check. StartDir is the system host directory or a
// folder below it, and every writer has the usual process default.
type CheckOptions struct {
	StartDir string
	Stdout   io.Writer
	Stderr   io.Writer
}

// Check compares the registry pins the system host declares with the
// system's lock, and fails when they disagree. It builds the host to read
// its graph, but never reads the registry or changes a source file, the
// lock or a scaffold record.
//
// It deliberately does not share planUpdate: that assembles every component
// of the system, so unrelated wiring errors would decide the verdict.
func Check(ctx context.Context, opts CheckOptions) error {
	if opts.StartDir == "" {
		opts.StartDir = "."
	}
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}

	host, hostDir, err := enclosingHost(opts.StartDir)
	if err != nil {
		return err
	}
	pins, err := hostPins(hostDir, opts.Stderr)
	if err != nil {
		return err
	}

	fmt.Fprintf(opts.Stderr, "building %s to read its graph\n", hostDir)
	t, err := topology.RunGraph(ctx, hostDir)
	switch {
	case ctx.Err() != nil:
		// A killed dotnet reports its signal, not the interrupt behind it.
		return ctx.Err()
	case errors.Is(err, exec.ErrNotFound):
		return &command.NotInstalledError{Binary: "dotnet", Hint: "the system host needs the .NET SDK"}
	case err != nil:
		return fmt.Errorf("read the graph of %s: %w", hostDir, err)
	}
	declared, err := t.DecodeMessages()
	if err != nil {
		return fmt.Errorf("read the graph of %s: %w", hostDir, err)
	}

	recorded := recordedSchemas(host.Values)
	var drifted, declaredPins int
	var behind, diverged, unpinned bool
	for _, m := range declared {
		if m.Schema != "" {
			declaredPins++
		}
		drift := pinDrift([]topology.Message{m}, pins)
		if len(drift) == 0 {
			continue
		}
		drifted++
		for _, d := range drift {
			fmt.Fprintln(opts.Stderr, d)
		}
		// sys update renders a pin only when the host's record is behind
		// the lock; it is a no-op for a host whose code alone disagrees.
		pin, pinned := pins.Entry(m.Name)
		schema, ok := recorded[m.Name]
		switch {
		case !pinned:
			unpinned = true
		case ok && schema != pin.SchemaVersion:
			behind = true
		default:
			diverged = true
		}
	}
	if drifted == 0 {
		fmt.Fprintf(opts.Stdout, "ok: %d registry pin(s) match %s\n", declaredPins, contracts.LockFileName)
		return nil
	}

	lines := []string{fmt.Sprintf("%d message(s) declared by the host disagree with %s", drifted, contracts.LockFileName)}
	if behind {
		lines = append(lines, fmt.Sprintf("run 'intropy sys update' from %s to render the pins the host's record is behind on", filepath.Dir(hostDir)))
	}
	if diverged {
		lines = append(lines, "correct declarations edited by hand in the host")
	}
	if unpinned {
		lines = append(lines, fmt.Sprintf("pin a message the lock does not hold: 'intropy sys update --message <message>' from %s", filepath.Dir(hostDir)))
	}
	return errors.New(strings.Join(lines, "\n"))
}

// enclosingHost finds the system host dir is in, and its absolute path.
func enclosingHost(dir string) (*template.Scaffold, string, error) {
	const hint = "run 'intropy sys check' from the system host directory"
	rec, root, err := template.FindScaffold(dir)
	if errors.Is(err, template.ErrScaffoldNotFound) {
		return nil, "", fmt.Errorf("%s is not in a system host\n%s", dir, hint)
	}
	if err != nil {
		return nil, "", err
	}
	if rec.Role != template.RoleSystemHost {
		return nil, "", fmt.Errorf("%s is not a system host\n%s", root, hint)
	}
	return rec, root, nil
}

// hostPins loads the lock of the contracts project beside the host. Unlike
// systemPins it refuses an ambiguous or unreadable workspace: an empty lock
// there would turn "cannot tell" into a verdict.
func hostPins(hostDir string, stderr io.Writer) (*contracts.Lock, error) {
	systemDir := filepath.Dir(hostDir)
	entries, warnings := template.ListScaffolds(systemDir)
	for _, w := range warnings {
		fmt.Fprintf(stderr, "warning: %v\n", w)
	}
	var shared []SharedLibrary
	var dirs []string
	for _, e := range entries {
		if e.Role == template.RoleSharedLibrary {
			shared = append(shared, SharedLibrary{Path: e.Path})
			dirs = append(dirs, e.Path)
		}
	}
	if len(shared) > 1 {
		return nil, fmt.Errorf("found %d shared contract projects (%s); a system has exactly one", len(shared), strings.Join(dirs, ", "))
	}
	if len(shared) == 0 && len(warnings) > 0 {
		return nil, fmt.Errorf("no contracts project found in %s, and part of it could not be read: %w", systemDir, errors.Join(warnings...))
	}
	return systemPins(shared)
}
