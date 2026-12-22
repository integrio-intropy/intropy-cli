package main

import (
	"fmt"
	"path"

	"github.com/integrio-intropy/intropy-cli/internal/authoring"
	"github.com/spf13/cobra"
)

type messageVersionFlags struct {
	schema string
	contentFlags
}

var messageVersionOpts messageVersionFlags

var messageVersionCmd = &cobra.Command{
	Use:   "version <message>",
	Short: "Add the next version of a message's schema",
	Long: "Add --schema as the next version of the message's schema in the registry's content folder. The newest version is the default unless the schema's schema.yaml names one. " +
		"The registry decides whether the version is allowed: a subscriber on the older version must accept every event the new one allows. When it refuses, nothing is written, and the way forward is a new message: 'intropy message create <message> --replaces <old>'. There is no override. " +
		"Published versions are never edited; a correction is the next version. " +
		"Systems keep the version they pin. Nothing is committed.",
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		schema, err := readSchema(messageVersionOpts.schema)
		if err != nil {
			return err
		}
		ctx, cancel := commandContext(cmd)
		defer cancel()
		stderr := cmd.ErrOrStderr()
		req := authoring.Request{Operation: authoring.OpVersion, Message: args[0], Schema: schema}
		err = changeContent(ctx, stderr, messageVersionOpts.contentFlags, req, func(r *authoring.Result) {
			fmt.Fprintf(stderr, "added version %s of %s\n", path.Base(r.Version), r.Schema)
			if r.Default != r.Version {
				fmt.Fprintf(stderr, "warning: version %s stays the default: the schema's schema.yaml sets defaultversionid\n", path.Base(r.Default))
			}
		})
		if refusedFor(err, authoring.ReasonBreaking) {
			return fmt.Errorf("message version: %w\npublish a breaking change as a new message: 'intropy message create <message> --replaces %s'", err, args[0])
		}
		if err != nil {
			return fmt.Errorf("message version: %w", err)
		}
		return nil
	},
}

func init() {
	f := messageVersionCmd.Flags()
	f.StringVar(&messageVersionOpts.schema, "schema", "", flagUsageSchema)
	_ = messageVersionCmd.MarkFlagFilename("schema", "json", "xsd")
	addContentFlags(messageVersionCmd, &messageVersionOpts.contentFlags)
	messageCmd.AddCommand(messageVersionCmd)
}
