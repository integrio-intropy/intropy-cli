package main

import (
	"github.com/integrio-intropy/intropy-cli/internal/system"
	"github.com/spf13/cobra"
)

// sys check compares the host's registry pins with the system's lock. The
// comparison lives in internal/system.Check; this file is plumbing.
var sysCheckCmd = &cobra.Command{
	Use:   "check",
	Short: "Check the system host's registry pins against the lock",
	Long: "Build the system host, run its graph verb, and compare the schema version each message declares with the pin " +
		"in the contracts project's contracts.lock.json. Each disagreement is printed on stderr and the command exits 1; " +
		"a host that does not build is a failure too. A pin no declared message uses is not a disagreement. " +
		"The registry is never read, and no source file, lock or scaffold record changes; the build itself writes its usual " +
		"output and may restore packages. " +
		"It checks registry pins only: 'dotnet run -- check' validates the topology. " +
		"Run it from the system host directory.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := commandContext(cmd)
		defer cancel()
		return system.Check(ctx, system.CheckOptions{
			Stdout: cmd.OutOrStdout(),
			Stderr: cmd.ErrOrStderr(),
		})
	},
}

func init() {
	sysCmd.AddCommand(sysCheckCmd)
}
