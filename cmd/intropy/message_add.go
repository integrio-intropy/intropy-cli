package main

import (
	"github.com/spf13/cobra"
)

// message add is retired: a pin follows from a component using the message,
// and the system owns moving it. The stub points there rather than failing
// with "unknown command", whatever flags it is given.
var messageAddCmd = &cobra.Command{
	Use:                "add <message>",
	Short:              "Pin a registry message in a system",
	Hidden:             true,
	DisableFlagParsing: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		return newUsageErrorf("message add is replaced by int create and sys update\n" +
			"a component's first use of a message pins it: 'intropy int create <template> --publishes <message>' or '--subscribes <message>'\n" +
			"to move a pin: 'intropy sys update --message <message>'")
	},
}

func init() {
	messageCmd.AddCommand(messageAddCmd)
}
