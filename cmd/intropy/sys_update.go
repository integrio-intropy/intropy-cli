package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/integrio-intropy/intropy-cli/internal/contracts"
	"github.com/integrio-intropy/intropy-cli/internal/system"
	"github.com/integrio-intropy/intropy-cli/internal/template"
	"github.com/spf13/cobra"
)

// sys update folds scaffolded integrations the system host does not yet
// declare into its rendered definitions. The diff and render live in
// internal/system.Update; this file is flag plumbing.
type sysUpdateFlags struct {
	output          string
	dryRun          bool
	force           bool
	templateVersion string
	templateRepo    string
	// messages are the pins to move, each <message>[@<version>] or '*'.
	messages                  []string
	registryURL, registryPath string
}

var sysUpdateFlagValues sysUpdateFlags

var sysUpdateCmd = &cobra.Command{
	Use:   "update",
	Short: "Fold orphaned components into the system host",
	Long: "Scan the workspace for integration scaffold records the system host does not declare, and re-render the host's " +
		"declaration files to include them. The host renders with the template pin its scaffold record stores. " +
		"An identical file is kept, a missing file is written, and a differing file is an error unless --force. " +
		"A declared component is never removed, even when its scaffold has disappeared. " +
		"--message also moves the system's pin on a registry message, to its schema's default version or <message>@<version>; '*' moves every pin. " +
		"A private message the registry now holds becomes pinned. The host is worked out first: when it cannot be updated, no pin moves. Without --message, no pin ever moves and the registry is not read. " +
		"Run it from the workspace root that contains the host and its sibling components.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if sysUpdateFlagValues.output != "" && sysUpdateFlagValues.output != "json" {
			return newUsageErrorf("invalid output format %q (allowed: json)", sysUpdateFlagValues.output)
		}
		outputJSON := ""
		if sysUpdateFlagValues.output == "json" {
			outputJSON = "-"
		}
		owner, repo, err := resolveTemplateRepo(sysUpdateFlagValues.templateRepo)
		if err != nil {
			return err
		}
		ctx, cancel := commandContext(cmd)
		defer cancel()
		moves, err := sysUpdateFlagValues.planPins(ctx, cmd.ErrOrStderr())
		if err != nil {
			return err
		}
		opts := system.UpdateOptions{
			Force:      sysUpdateFlagValues.force,
			DryRun:     sysUpdateFlagValues.dryRun,
			OutputJSON: outputJSON,
			Stdout:     cmd.OutOrStdout(),
			Stderr:     cmd.ErrOrStderr(),
			UserAgent:  userAgent(),
			Owner:      owner,
			Repo:       repo,
			Version:    sysUpdateFlagValues.templateVersion,
		}
		if moves == nil {
			return system.Update(ctx, opts)
		}
		opts.Pins = moves.change
		return moves.apply(ctx, cmd.ErrOrStderr(), opts)
	},
}

// pinMoves is the pins one update moves, worked out and not written.
type pinMoves struct {
	project string
	folder  string
	change  *contracts.Change
}

// planPins resolves --message against the registry, or returns nil without
// it.
func (f sysUpdateFlags) planPins(ctx context.Context, stderr io.Writer) (*pinMoves, error) {
	if len(f.messages) == 0 {
		if f.registryURL != "" || f.registryPath != "" {
			return nil, newUsageErrorf("--registry-url and --registry-path need --message: without it the registry is not read")
		}
		return nil, nil
	}
	if err := checkSystemFolder("."); err != nil {
		return nil, err
	}
	project := contractsProject(".")
	if project == "" {
		return nil, errors.New("this folder has no contracts project, so no message to pin\nrun it from the workspace root that contains the host and its sibling components")
	}
	lock, err := contracts.Load(project)
	if err != nil {
		return nil, err
	}
	refs, err := f.messageRefs(lock)
	if err != nil {
		return nil, err
	}

	source := newPinSource(f.registryPath, f.registryURL)
	var pins []contracts.Pin
	for _, ref := range refs {
		// A pin keeps its payload type: the components compile against it.
		pinned, ok := lock.Entry(ref.name)
		contract := pinned.Contract
		if !ok {
			if contract, ok = declaredMessage(".", ref.name); !ok {
				return nil, newUsageErrorf("no component of this system uses %s\nadd one with 'intropy int create <template> --publishes %s' or '--subscribes %s'", ref.name, ref.name, ref.name)
			}
		}
		pin, err := source.resolve(ctx, stderr, ref, contract, time.Now())
		if asNotFound(err) {
			return nil, errors.New(source.notFound(ref.name))
		}
		if err != nil {
			return nil, err
		}
		pins = append(pins, pin)
	}
	change, err := contracts.Plan(project, pins...)
	if err != nil {
		return nil, err
	}
	return &pinMoves{project: project, folder: f.registryPath, change: change}, nil
}

// messageRefs parses --message, with '*' as every message lock pins.
func (f sysUpdateFlags) messageRefs(lock *contracts.Lock) ([]messageRef, error) {
	var refs []messageRef
	seen := map[string]bool{}
	for _, v := range f.messages {
		if v == "*" {
			if len(f.messages) > 1 {
				return nil, newUsageErrorf("--message '*' is every pin: give it alone")
			}
			if len(lock.Messages) == 0 {
				return nil, errors.New("this system pins no registry messages")
			}
			for _, e := range lock.Messages {
				refs = append(refs, messageRef{name: e.Message})
			}
			return refs, nil
		}
		ref, err := parseMessageRef("--message", v)
		if err != nil {
			return nil, err
		}
		if seen[ref.name] {
			return nil, newUsageErrorf("--message names %s twice", ref.name)
		}
		seen[ref.name] = true
		refs = append(refs, ref)
	}
	return refs, nil
}

// apply updates the host with the pins and reports them. A system without a
// host yet has nothing to bring along: 'sys create' reads the pins.
func (m *pinMoves) apply(ctx context.Context, stderr io.Writer, opts system.UpdateOptions) error {
	if hosts, _ := template.ListSystemHosts("."); len(hosts) == 0 {
		if !opts.DryRun {
			if err := m.change.Write(); err != nil {
				return err
			}
		}
		fmt.Fprintln(stderr, "no system host to update")
	} else if err := system.Update(ctx, opts); err != nil {
		return err
	}
	if opts.DryRun {
		for _, r := range m.change.Results {
			if r.Outcome != contracts.Kept {
				fmt.Fprintf(stderr, "would pin %s @ %s\n", r.Entry.Message, r.Entry.SchemaVersion)
			}
		}
		return nil
	}
	reportPins(stderr, m.project, m.change.Results)
	var rebuild []string
	for _, r := range m.change.Results {
		if r.Outcome == contracts.Kept {
			continue
		}
		rebuild = append(rebuild, r.Entry.Contract)
		if r.Outcome != contracts.Added {
			continue
		}
		for _, file := range handWritten(m.project, r.Entry.Contract) {
			fmt.Fprintf(stderr, "delete %s: the build now generates %s from the stored schema\n", relToWorkdir(file), r.Entry.Contract)
		}
	}
	if len(rebuild) > 0 {
		warnUnpublished(stderr, m.folder)
		fmt.Fprintf(stderr, "next: rebuild the components that use %s\n", strings.Join(rebuild, ", "))
	}
	return nil
}

// handWritten finds the source file a private message's contract was written
// in: named after the type, whatever the language, at the top of the
// contracts project, where the templates put it.
func handWritten(project, contract string) []string {
	entries, err := os.ReadDir(project)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if name := e.Name(); !e.IsDir() && strings.TrimSuffix(name, filepath.Ext(name)) == contract {
			out = append(out, filepath.Join(project, name))
		}
	}
	return out
}

func init() {
	f := sysUpdateCmd.Flags()
	f.StringVar(&sysUpdateFlagValues.output, "output", "", flagUsageOutputJSONOnly)
	f.BoolVar(&sysUpdateFlagValues.dryRun, "dry-run", false, "print the update plan without writing files or the scaffold record")
	f.BoolVar(&sysUpdateFlagValues.force, "force", false, "overwrite declaration files that differ from the rendered update")
	f.StringVar(&sysUpdateFlagValues.templateVersion, "template-version", "", "override the template release tag the host record pins")
	f.StringVar(&sysUpdateFlagValues.templateRepo, "template-repo", "", flagUsageTemplateRepo)
	f.StringArrayVar(&sysUpdateFlagValues.messages, "message", nil, "registry message whose pin to move, as <message> or <message>@<version> (repeatable; '*' for every pin)")
	f.StringVar(&sysUpdateFlagValues.registryURL, "registry-url", "", flagUsageRegistryURL)
	f.StringVar(&sysUpdateFlagValues.registryPath, "registry-path", "", flagUsageReadRegistryPath)
	_ = sysUpdateCmd.MarkFlagDirname("registry-path")
	sysCmd.AddCommand(sysUpdateCmd)
}
