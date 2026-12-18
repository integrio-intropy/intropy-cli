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
	registryURL string
	from        string
	contract    string
}

var messageAddOpts messageAddFlags

var messageAddCmd = &cobra.Command{
	Use:   "add <message> [dir]",
	Short: "Pin a registry message in a system",
	Long: "Pin a registry message in the system folder dir (default current directory): the folder holding the system's components, host and contracts project, or an empty folder for a new system. so its components can use it with 'intropy int create --subscribes' or '--publishes'. " +
		"The message's schema resolves to its default version: the version xid goes into the contracts project's contracts.lock.json, and the schema document is vendored beside it under schemas/. " +
		"Without a contracts project yet, both go into Contracts/, and the first 'int create' scaffolds the project around them. " +
		"A message the system already pins keeps its pin. " +
		"The pin names the payload type the components use: --contract, else the PascalCase of the message. " +
		"The contract comes from --from, a registry export file, else from the registry at --registry-url or registryUrl.",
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
		reader, err := registryReader(messageAddOpts.from, messageAddOpts.registryURL)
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
// reads. The contract name is contract when given, else the
// PascalCase of the message, the name the templates derive for a payload
// type.
func addMessage(ctx context.Context, stderr io.Writer, message, contract, systemDir string, reader xregistry.Reader, now time.Time) error {
	if contract == "" {
		contract = template.PascalCase(message)
	}
	project := contractsProject(systemDir)
	if project == "" {
		project = filepath.Join(systemDir, defaultContractsDir)
	}
	lock, err := contracts.Load(project)
	if err != nil {
		return err
	}
	if e, ok := lock.Entry(message); ok {
		fmt.Fprintf(stderr, "%s is already pinned by this system @ %s\n", message, e.SchemaVersion)
		return nil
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
	e, _, err := contracts.Vendor(project, contracts.Pin{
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
	fmt.Fprintf(stderr, "pinned %s @ %s in %s\n", e.Message, e.SchemaVersion, relToWorkdir(filepath.Join(project, contracts.LockFileName)))
	how := ""
	if c.Bundled {
		how = " (bundled with the registry schemas it references)"
	}
	fmt.Fprintf(stderr, "vendored %s%s\n", relToWorkdir(filepath.Join(project, filepath.FromSlash(e.File))), how)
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
	f.StringVar(&messageAddOpts.from, "from", "", flagUsageFrom)
	f.StringVar(&messageAddOpts.contract, "contract", "", "payload type name for the pin (default: the PascalCase of the message)")
	_ = messageAddCmd.MarkFlagFilename("from", "json")
	messageCmd.AddCommand(messageAddCmd)
}
