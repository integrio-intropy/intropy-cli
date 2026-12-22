package main

import (
	"fmt"
	"strings"

	"github.com/integrio-intropy/intropy-cli/internal/authoring"
	"github.com/spf13/cobra"
)

type messageDeprecateFlags struct {
	effective, removal, alternative, docs string
	contentFlags
}

var messageDeprecateOpts messageDeprecateFlags

var messageDeprecateCmd = &cobra.Command{
	Use:   "deprecate <message>",
	Short: "Deprecate a message or one version of its schema",
	Long: "Mark a message as deprecated in the registry's content folder, or one version of its schema when <message> is written <message>@<version>. " +
		"--alternative names what to use instead: another message, a registry path or an absolute URL, or, for a schema version, another version of the same schema. " +
		"An earlier deprecation is replaced as a whole, so give every value again. " +
		"Schema documents are never touched and nothing is deleted; a system that pins the message gets a warning, and after the removal date a refusal. " +
		"The registry checks the result, and nothing is written when it refuses. Nothing is committed or published.",
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		o := messageDeprecateOpts
		message, version, versioned := strings.Cut(args[0], "@")
		if message == "" || versioned && version == "" {
			return newUsageErrorf("%q is not <message> or <message>@<version>", args[0])
		}
		if o.effective == "" {
			return newUsageErrorf("--effective is required: the date the deprecation starts, for example 2027-01-15")
		}
		effective, err := parseDate("effective", o.effective)
		if err != nil {
			return err
		}
		removal, err := parseDate("removal", o.removal)
		if err != nil {
			return err
		}
		req := authoring.Request{
			Operation:     authoring.OpDeprecate,
			Message:       message,
			SchemaVersion: version,
			Deprecation:   &authoring.Deprecation{Effective: effective, Removal: removal, Alternative: o.alternative, Docs: o.docs},
		}
		ctx, cancel := commandContext(cmd)
		defer cancel()
		stderr := cmd.ErrOrStderr()
		err = changeContent(ctx, stderr, o.contentFlags, req, func(r *authoring.Result) {
			if versioned {
				fmt.Fprintf(stderr, "deprecated %s\n", r.Version)
			} else {
				fmt.Fprintf(stderr, "deprecated message %s\n", message)
			}
		})
		if err != nil {
			return fmt.Errorf("message deprecate: %w", err)
		}
		return nil
	},
}

func init() {
	f := messageDeprecateCmd.Flags()
	o := &messageDeprecateOpts
	f.StringVar(&o.effective, "effective", "", "date the deprecation starts, for example 2027-01-15 (required)")
	f.StringVar(&o.removal, "removal", "", "date from which it must not be used, for example 2027-06-01")
	f.StringVar(&o.alternative, "alternative", "", "what to use instead")
	f.StringVar(&o.docs, "docs", "", "URL of migration documentation")
	addContentFlags(messageDeprecateCmd, &o.contentFlags)
	messageCmd.AddCommand(messageDeprecateCmd)
}
