package main

import (
	"fmt"
	"path/filepath"

	"github.com/integrio-intropy/intropy-cli/internal/authoring"
	"github.com/spf13/cobra"
)

type messageInitFlags struct {
	baseURL, name, description, registryPath string
}

var messageInitOpts messageInitFlags

var messageInitCmd = &cobra.Command{
	Use:   "init <registry-id>",
	Short: "Start a registry in an empty content folder",
	Long: "Write registry.yaml, the file every registry needs, into the content folder at --registry-path or registryPath, creating the folder when it is missing. " +
		"The other files follow from 'intropy message create'. " +
		"--base-url is where the registry is or will be served; it is the origin of the absolute URLs the registry writes, and nothing contacts it here. This is the only authoring command that needs no running registry. " +
		"Fails when the folder already holds a registry. Nothing is committed.",
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		if messageInitOpts.baseURL == "" {
			return newUsageErrorf("--base-url is required: the URL the registry is or will be served at")
		}
		root, err := contentRoot(messageInitOpts.registryPath)
		if err != nil {
			return err
		}
		file, err := authoring.Init(root, args[0], messageInitOpts.baseURL, messageInitOpts.name, messageInitOpts.description)
		if err != nil {
			return fmt.Errorf("message init: %w", err)
		}
		stderr := cmd.ErrOrStderr()
		fmt.Fprintf(stderr, "created registry %s in %s\n", args[0], relToWorkdir(filepath.Clean(root)))
		fmt.Fprintf(stderr, "wrote   %s\n", relToWorkdir(file))
		return nil
	},
}

func init() {
	f := messageInitCmd.Flags()
	f.StringVar(&messageInitOpts.baseURL, "base-url", "", "URL the registry is or will be served at (required)")
	f.StringVar(&messageInitOpts.name, "name", "", "display name of the registry")
	f.StringVar(&messageInitOpts.description, "description", "", "description of the registry")
	f.StringVar(&messageInitOpts.registryPath, "registry-path", "", flagUsageRegistryPath)
	_ = messageInitCmd.MarkFlagDirname("registry-path")
	messageCmd.AddCommand(messageInitCmd)
}
