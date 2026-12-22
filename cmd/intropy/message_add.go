package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/integrio-intropy/intropy-cli/internal/contracts"
	"github.com/integrio-intropy/intropy-cli/internal/template"
	"github.com/integrio-intropy/intropy-cli/internal/xregistry"
	"github.com/spf13/cobra"
)

type messageAddFlags struct {
	registryURL  string
	registryPath string
	contract     string
}

var messageAddOpts messageAddFlags

var messageAddCmd = &cobra.Command{
	Use:   "add <message> [dir]",
	Short: "Pin a registry message in a system, or move its pin",
	Long: "Pin a registry message in the system folder dir (default current directory): the folder holding the system's components, host and contracts project, or an empty folder for a new system. so its components can use it with 'intropy int create --subscribes' or '--publishes'. " +
		"The message's schema resolves to its default version: the version xid goes into the contracts project's contracts.lock.json, and the schema document is vendored beside it under schemas/. " +
		"Without a contracts project yet, both go into Contracts/, and the first 'int create' scaffolds the project around them. " +
		"A message the system already pins is re-pinned: its pin moves to the message's current default version and the schema document is vendored again; a pin already on that version is kept. Run 'intropy sys update' afterwards so the host declares the new version. " +
		"The pin names the payload type the components use: --contract, else the PascalCase of the message. A re-pin keeps the pin's payload type. " +
		"The contract comes from the registry at --registry-url or registryUrl, or with --registry-path from the content in a folder, as that registry would serve it.",
	Args: usageArgs(cobra.RangeArgs(1, 2)),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir := "."
		if len(args) == 2 {
			dir = args[1]
		}
		if info, err := os.Stat(dir); err != nil {
			return fmt.Errorf("message add: %w", err)
		} else if !info.IsDir() {
			return newUsageErrorf("message add: %s is not a directory", dir)
		}
		if err := checkSystemFolder(dir); err != nil {
			return err
		}
		if c := messageAddOpts.contract; c != "" && !contractName.MatchString(c) {
			return newUsageErrorf("invalid --contract %q (a type name: a letter, then letters or digits)", c)
		}
		reader, err := registryReader(messageAddOpts.registryPath, messageAddOpts.registryURL)
		if err != nil {
			return err
		}
		return addMessage(cmd.Context(), cmd.ErrOrStderr(), args[0], messageAddOpts.contract, dir, reader, time.Now())
	},
}

// contractName is the shape of a payload type name: a C# identifier without
// underscores, as the templates write them.
var contractName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*$`)

// addMessage pins message in the system under systemDir from what reader
// reads, or moves the system's pin on it to the message's current default
// version. The contract name is contract when given, else the PascalCase of
// the message, the name the templates derive for a payload type. A re-pin
// keeps the pin's contract: components compile against it, so a different
// one is refused.
func addMessage(ctx context.Context, stderr io.Writer, message, contract, systemDir string, reader xregistry.Reader, now time.Time) error {
	project := contractsProject(systemDir)
	if project == "" {
		project = filepath.Join(systemDir, defaultContractsDir)
	}
	lock, err := contracts.Load(project)
	if err != nil {
		return err
	}
	previous, pinned := lock.Entry(message)
	switch {
	case pinned && contract != "" && contract != previous.Contract:
		return newUsageErrorf("--contract %s conflicts with the pin's contract %s: the system's components compile against %s\nre-pin without --contract to keep it", contract, previous.Contract, previous.Contract)
	case pinned:
		contract = previous.Contract
	case contract == "":
		contract = template.PascalCase(message)
	}

	doc, err := reader.Export(ctx)
	if err != nil {
		return fmt.Errorf("message add: %w", err)
	}
	c, err := xregistry.ResolveContract(doc, message, now)
	var notFound *xregistry.MessageNotFoundError
	if errors.As(err, &notFound) {
		return unlistedMessageError(message, reader.Source(), xregistry.SimilarMessages(doc, message, 3))
	}
	if err != nil {
		return fmt.Errorf("message add: %w", err)
	}
	for _, w := range c.Warnings {
		fmt.Fprintf(stderr, "warning: %s\n", w)
	}

	if err := os.MkdirAll(project, 0o755); err != nil {
		return err
	}
	e, outcome, err := contracts.Vendor(project, contracts.Pin{
		Message:       c.Message,
		Group:         c.Group,
		Schema:        c.Schema,
		SchemaID:      c.SchemaID,
		SchemaVersion: c.SchemaVersion,
		Format:        c.Format,
		Contract:      contract,
		Document:      c.Document,
	})
	if err != nil {
		return fmt.Errorf("message add: %w", err)
	}
	lockPath := relToWorkdir(filepath.Join(project, contracts.LockFileName))
	switch {
	case outcome == contracts.Kept:
		fmt.Fprintf(stderr, "%s is pinned by this system @ %s, the registry's default version\n", e.Message, e.SchemaVersion)
		return nil
	case outcome == contracts.Moved && previous.SchemaVersion != e.SchemaVersion:
		fmt.Fprintf(stderr, "re-pinned %s @ %s (was %s) in %s\n", e.Message, e.SchemaVersion, previous.SchemaVersion, lockPath)
	case outcome == contracts.Moved:
		fmt.Fprintf(stderr, "re-vendored %s @ %s in %s\n", e.Message, e.SchemaVersion, lockPath)
	default:
		fmt.Fprintf(stderr, "pinned %s @ %s in %s\n", e.Message, e.SchemaVersion, lockPath)
	}
	how := ""
	if c.Bundled {
		how = " (bundled with the registry schemas it references)"
	}
	fmt.Fprintf(stderr, "vendored %s%s\n", relToWorkdir(filepath.Join(project, filepath.FromSlash(e.File))), how)
	if outcome == contracts.Moved {
		fmt.Fprintf(stderr, "run 'intropy sys update' so the host declares the new pin, then rebuild the components that use %s\n", e.Contract)
	}
	return nil
}

// unlistedMessageError names the source searched and its near misses.
func unlistedMessageError(message, source string, similar []string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "message %s not found in %s", message, source)
	if len(similar) > 0 {
		fmt.Fprintf(&b, "\nclosest: %s", strings.Join(similar, ", "))
	}
	return errors.New(b.String())
}

func init() {
	f := messageAddCmd.Flags()
	f.StringVar(&messageAddOpts.registryURL, "registry-url", "", flagUsageRegistryURL)
	f.StringVar(&messageAddOpts.registryPath, "registry-path", "", flagUsageReadRegistryPath)
	f.StringVar(&messageAddOpts.contract, "contract", "", "payload type name for the pin (default: the PascalCase of the message)")
	_ = messageAddCmd.MarkFlagDirname("registry-path")
	messageCmd.AddCommand(messageAddCmd)
}
