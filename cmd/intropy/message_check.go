package main

import (
	"context"
	"fmt"
	"io"

	"github.com/integrio-intropy/intropy-cli/internal/authoring"
	"github.com/integrio-intropy/intropy-cli/internal/command"
	"github.com/spf13/cobra"
)

type messageCheckFlags struct {
	base string
	contentFlags
}

var messageCheckOpts messageCheckFlags

var messageCheckCmd = &cobra.Command{
	Use:   "check",
	Short: "Check the registry's content folder",
	Long: "Have the registry check the content folder as it would before serving it, and compare its published schema and API versions with the merge base of --base and HEAD, uncommitted edits included. " +
		"Prints every problem on stderr and exits 1 when the content has errors or a published version changed; warnings do not fail the check. " +
		"Use it after an edit made by hand, before it is reviewed. " +
		"Without a git repository, or before its first commit, nothing is published and only the content is checked. " +
		"The registry at --registry-url or registryUrl stores nothing of what it is sent, and nothing is written.",
	Args: usageArgs(cobra.NoArgs),
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := commandContext(cmd)
		defer cancel()
		if err := checkContent(ctx, cmd.OutOrStdout(), cmd.ErrOrStderr(), messageCheckOpts); err != nil {
			return fmt.Errorf("message check: %w", err)
		}
		return nil
	},
}

func checkContent(ctx context.Context, stdout, stderr io.Writer, o messageCheckFlags) error {
	root, files, client, err := openContent(o.contentFlags)
	if err != nil {
		return err
	}
	published, commit, err := authoring.PublishedAt(ctx, command.ExecRunner{}, root, o.base)
	if err != nil {
		return err
	}
	result, err := client.Do(ctx, authoring.Request{Operation: authoring.OpCheck, Files: files, Base: published})
	if err != nil {
		return err
	}
	failures := 0
	for _, i := range result.Issues {
		fmt.Fprintf(stderr, "%s: %s: %s\n", i.Level, i.File, i.Message)
		if i.IsError() {
			failures++
		}
	}
	compared := "no published versions to compare with"
	if p := result.Published; p != nil {
		for _, w := range p.Warnings {
			fmt.Fprintf(stderr, "warning: %s\n", w)
		}
		for _, v := range p.Violations {
			fmt.Fprintf(stderr, "error: %s\n", v)
		}
		if len(p.Violations) > 0 {
			fmt.Fprintln(stderr, "published versions never change: restore the document and add the correction with 'intropy message version'")
		}
		failures += len(p.Violations)
		compared = fmt.Sprintf("%d published version(s) unchanged since %.7s", p.Checked, commit)
	} else if len(published) > 0 {
		return fmt.Errorf("the registry did not compare the published versions")
	}
	if failures > 0 {
		return fmt.Errorf("%d problem(s) in %s", failures, root)
	}
	fmt.Fprintf(stdout, "ok: the content is valid, %s\n", compared)
	return nil
}

func init() {
	f := messageCheckCmd.Flags()
	f.StringVar(&messageCheckOpts.base, "base", "", "branch or commit whose published versions must be unchanged (default: the remote's main branch, else the local one)")
	addContentFlags(messageCheckCmd, &messageCheckOpts.contentFlags)
	messageCmd.AddCommand(messageCheckCmd)
}
