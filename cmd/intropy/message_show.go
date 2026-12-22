package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/integrio-intropy/intropy-cli/internal/contracts"
	"github.com/integrio-intropy/intropy-cli/internal/xregistry"
	"github.com/spf13/cobra"
)

type messageShowFlags struct {
	output       string
	registryURL  string
	registryPath string
}

var messageShowOpts messageShowFlags

var messageShowCmd = &cobra.Command{
	Use:   "show <ref> [dir]",
	Short: "Show one message's definition",
	Long: "Show one message's definition by reference — the bare message id or a /messagegroups/<gid>/messages/<mid> xid. " +
		"A workspace publish (a scalar publishes value in a scaffold record under dir, default current directory) resolves locally; everything else reads the registry, or with --registry-path the content in a folder, as the registry would serve it. " +
		"The definition covers the envelope metadata, the labels, every version of the schema with its deprecation, and the version the system under dir pins, if it does. " +
		"Use --output json for the same document machine-readable.",
	Args: usageArgs(cobra.RangeArgs(1, 2)),
	RunE: func(cmd *cobra.Command, args []string) error {
		ref := args[0]
		dir := "."
		if len(args) == 2 {
			dir = args[1]
		}
		if err := validateOutputFlag(messageShowOpts.output, "json", "plain"); err != nil {
			return err
		}
		if info, err := os.Stat(dir); err != nil {
			return fmt.Errorf("message show: %w", err)
		} else if !info.IsDir() {
			return newUsageErrorf("message show: %s is not a directory", dir)
		}

		// Workspace first: a local publish answers without the network, and
		// a name both sides declare is displayed with its local source.
		var wsWarnings []error
		for _, e := range workspaceMessages(dir, func(w error) { wsWarnings = append(wsWarnings, w) }) {
			if e.Message == ref {
				for _, w := range wsWarnings {
					fmt.Fprintln(cmd.ErrOrStderr(), "warning:", w)
				}
				// The publisher's system holds the pin, wherever dir is.
				if err := withPin(filepath.Dir(e.Path), &e); err != nil {
					return err
				}
				return printMessage(cmd, &e, messageShowOpts.output)
			}
		}
		for _, w := range wsWarnings {
			fmt.Fprintln(cmd.ErrOrStderr(), "warning:", w)
		}

		reader, err := registryReader(messageShowOpts.registryPath, messageShowOpts.registryURL)
		if err != nil {
			return err
		}
		e, err := registryMessage(cmd.Context(), reader, ref)
		if err != nil {
			return err
		}
		if err := withPin(dir, e); err != nil {
			return err
		}
		return printMessage(cmd, e, messageShowOpts.output)
	},
}

// printMessage writes one message: human rows to stdout, or the JSON
// document. Diagnostics never share the stdout stream.
func printMessage(cmd *cobra.Command, e *MessageEntry, output string) error {
	if output == "json" {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(e)
	}

	fmt.Fprintf(cmd.OutOrStdout(), "message:   %s\n", e.Message)
	fmt.Fprintf(cmd.OutOrStdout(), "source:    %s\n", e.Source)
	if e.Type != "" && e.Type != e.Message {
		fmt.Fprintf(cmd.OutOrStdout(), "type:      %s\n", e.Type)
	}
	if e.Envelope != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "envelope:  %s\n", e.Envelope)
	}
	if e.Group != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "group:     %s\n", e.Group)
	}
	if e.Description != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "description: %s\n", e.Description)
	}
	for _, k := range slices.Sorted(maps.Keys(e.Labels)) {
		fmt.Fprintf(cmd.OutOrStdout(), "label:     %s=%s\n", k, e.Labels[k])
	}
	if e.Deprecated != nil {
		fmt.Fprintf(cmd.OutOrStdout(), "deprecated: %s\n", deprecationText(e.Deprecated))
	}
	if e.Path != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "path:      %s\n", e.Path)
	}
	if e.Contract != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "contract:  %s\n", e.Contract)
	}
	if len(e.Channels) > 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "channels:  %s\n", strings.Join(e.Channels, ", "))
	}
	if e.DataSchema != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "dataschema: %s\n", e.DataSchema)
	}
	if e.DataSchemaURL != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "dataschemaurl: %s\n", e.DataSchemaURL)
	}
	if e.Format != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "format:    %s\n", e.Format)
	}
	if len(e.Versions) > 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "versions:  %s\n", versionsText(e.Versions))
	}
	if e.Registry != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "registry:  %s\n", e.Registry)
	}
	if e.Pinned != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "pinned:    %s\n", e.Pinned)
	}
	for _, kv := range e.EnvelopeMeta {
		required := ""
		if kv.Required {
			required = " (required)"
		}
		value := "-"
		if kv.Value != "" {
			value = kv.Value
		}
		fmt.Fprintf(cmd.OutOrStdout(), "envelope %s: %s%s\n", kv.Name, value, required)
	}
	return nil
}

// versionsText lists a schema's versions on one line: 1, 2 (default).
func versionsText(versions []schemaVersionEntry) string {
	out := make([]string, len(versions))
	for i, v := range versions {
		var notes []string
		if v.Default {
			notes = append(notes, "default")
		}
		if v.Deprecated != nil {
			notes = append(notes, "deprecated: "+deprecationText(v.Deprecated))
		}
		out[i] = v.Version
		if len(notes) > 0 {
			out[i] += " (" + strings.Join(notes, "; ") + ")"
		}
	}
	return strings.Join(out, ", ")
}

// deprecationText is what a developer acts on: when, and what to use instead.
func deprecationText(d *xregistry.Deprecation) string {
	var parts []string
	if d.Effective != nil {
		parts = append(parts, "effective "+d.Effective.Format(time.DateOnly))
	}
	if d.Removal != nil {
		parts = append(parts, "removal "+d.Removal.Format(time.DateOnly))
	}
	if d.Alternative != "" {
		parts = append(parts, "use "+d.Alternative)
	}
	if len(parts) == 0 {
		return "yes"
	}
	return strings.Join(parts, ", ")
}

// withPin adds the pin the system under dir holds for the message, and the
// contract type the pin generates. A system that pins nothing adds nothing.
func withPin(dir string, e *MessageEntry) error {
	project := contractsProject(dir)
	if project == "" {
		return nil
	}
	lock, err := contracts.Load(project)
	if err != nil {
		return err
	}
	if pin, ok := lock.Entry(e.Message); ok {
		e.Pinned = pin.SchemaVersion
		e.Contract = pin.Contract
	}
	return nil
}

func init() {
	f := messageShowCmd.Flags()
	f.StringVarP(&messageShowOpts.output, "output", "o", "plain", flagUsageOutput)
	f.StringVar(&messageShowOpts.registryURL, "registry-url", "", flagUsageRegistryURL)
	f.StringVar(&messageShowOpts.registryPath, "registry-path", "", flagUsageReadRegistryPath)
	messageCmd.AddCommand(messageShowCmd)
}
