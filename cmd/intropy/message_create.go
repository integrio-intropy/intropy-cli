package main

import (
	"fmt"

	"github.com/integrio-intropy/intropy-cli/internal/authoring"
	"github.com/spf13/cobra"
)

type messageCreateFlags struct {
	group, schema, schemaGroup, schemaID string
	description, replaces, removal       string
	labels, require                      []string
	contentFlags
}

var messageCreateOpts messageCreateFlags

var messageCreateCmd = &cobra.Command{
	Use:   "create <message>",
	Short: "Define a message and version 1 of its schema",
	Long: "Define a message in the registry's content folder: the message, and its payload schema as version 1. <message> is the CloudEvents type and is unique in the registry. " +
		"--schema is a JSON Schema 2020-12 or XSD 1.0 file, stored as it is. Groups that do not exist are created; a schema group holds one format, so XSD and JSON payloads need different ones (--schema-group). " +
		"--replaces defines the message as the successor of another, for a change that is not forward compatible: labels, description and required attributes are taken over, and the old message is deprecated with this one as its alternative. " +
		"The registry checks the result against its rules; when it refuses, for example over a missing label, nothing is written. Nothing is committed or published.",
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		o := messageCreateOpts
		if o.group == "" {
			return newUsageErrorf("--group is required: the message group, for example fluxia.product")
		}
		if o.removal != "" && o.replaces == "" {
			return newUsageErrorf("--removal needs --replaces: it is the date the replaced message stops")
		}
		labels, err := parseLabels(o.labels)
		if err != nil {
			return err
		}
		removal, err := parseDate("removal", o.removal)
		if err != nil {
			return err
		}
		schema, err := readSchema(o.schema)
		if err != nil {
			return err
		}
		req := authoring.Request{
			Operation:   authoring.OpCreate,
			Message:     args[0],
			Group:       o.group,
			Schema:      schema,
			SchemaGroup: o.schemaGroup,
			SchemaID:    o.schemaID,
			Description: o.description,
			Labels:      labels,
			Require:     o.require,
			Replaces:    o.replaces,
		}
		if removal != nil {
			req.Deprecation = &authoring.Deprecation{Removal: removal}
		}
		ctx, cancel := commandContext(cmd)
		defer cancel()
		stderr := cmd.ErrOrStderr()
		err = changeContent(ctx, stderr, o.contentFlags, req, func(r *authoring.Result) {
			fmt.Fprintf(stderr, "created message %s in group %s\n", args[0], o.group)
			fmt.Fprintf(stderr, "created schema %s @ version 1\n", r.Schema)
			if o.replaces != "" {
				fmt.Fprintf(stderr, "deprecated message %s\n", o.replaces)
			}
		})
		if refusedFor(err, authoring.ReasonExists) {
			return fmt.Errorf("message create: %w\nadd a schema version with 'intropy message version <message> --schema <file>', or name another schema with --schema-id", err)
		}
		if err != nil {
			return fmt.Errorf("message create: %w", err)
		}
		return nil
	},
}

func init() {
	f := messageCreateCmd.Flags()
	o := &messageCreateOpts
	f.StringVar(&o.group, "group", "", "message group (required)")
	f.StringVar(&o.schema, "schema", "", flagUsageSchema)
	f.StringArrayVar(&o.labels, "label", nil, "label as <key>=<value> (repeatable)")
	f.StringVar(&o.description, "description", "", "what the message tells its subscribers")
	f.StringSliceVar(&o.require, "require", nil, "CloudEvents attributes every event carries besides type, comma-separated")
	f.StringVar(&o.schemaGroup, "schema-group", "", "schema group (default: the message group)")
	f.StringVar(&o.schemaID, "schema-id", "", "schema id (default: the message without its group prefix, dots as hyphens, plus .v1)")
	f.StringVar(&o.replaces, "replaces", "", "message this one succeeds")
	f.StringVar(&o.removal, "removal", "", "date the replaced message stops, for example 2027-06-01")
	_ = messageCreateCmd.MarkFlagFilename("schema", "json", "xsd")
	addContentFlags(messageCreateCmd, &o.contentFlags)
	messageCmd.AddCommand(messageCreateCmd)
}
