package main

import (
	"sort"

	"github.com/integrio-intropy/intropy-cli/internal/config"
	"github.com/integrio-intropy/intropy-cli/internal/template"
	"github.com/integrio-intropy/intropy-cli/internal/xregistry"
	"github.com/spf13/cobra"
)

// messageCmd groups the message surface: discovery over the read-only
// xRegistry and the workspace's scaffold records, and `message add`, the
// one command that pins a registry message in a system.
var messageCmd = &cobra.Command{
	Use:   "message",
	Short: "Discover messages and pin registry messages",
	Long: "Discover and pin messages. 'message list' merges the read-only xRegistry with the messages the workspace's scaffold records declare through scalar publishes values; " +
		"'message show <ref>' prints one message's definition; 'message add <message>' pins a registry message in a system. Reading the registry requires registryUrl to be configured — there is no default",
}

// resolveRegistryURL layers the --registry-url flag over the config, the
// same precedence every other setting uses.
func resolveRegistryURL(flagURL string) (string, error) {
	cfg, err := config.Load()
	if err != nil {
		return "", err
	}
	url, err := cfg.Resolve(config.Flags{RegistryURL: flagURL}).RequireRegistryURL()
	if err != nil {
		return "", newUsageErrorf("%v", err)
	}
	return url, nil
}

// registryReader picks where a message command reads the registry: the
// export file --from names, else the registry at the resolved
// --registry-url. An unconfigured registry is a usage error naming every
// way to set it; there is no guessed default.
func registryReader(from, flagURL string) (xregistry.Reader, error) {
	if from != "" {
		if flagURL != "" {
			return nil, newUsageErrorf("cannot combine --from with --registry-url (one registry source)")
		}
		return xregistry.NewFile(from), nil
	}
	url, err := resolveRegistryURL(flagURL)
	if err != nil {
		return nil, err
	}
	return newXRegistryClient(url)
}

// flagUsageFrom is the --from flag every message command shares.
const flagUsageFrom = "registry export file to read instead of a registry (the export.json a registry build writes)"

func newXRegistryClient(url string) (*xregistry.Client, error) {
	return xregistry.New(url, xregistry.WithUserAgent(userAgent()))
}

// workspaceMessages indexes the publishes declarations under dir. Scan and
// parse warnings are non-fatal: a malformed sibling record must not hide
// the messages the rest of the workspace declares.
func workspaceMessages(dir string, warnf func(error)) []MessageEntry {
	entries, warnings := template.ListScaffolds(dir)
	for _, w := range warnings {
		warnf(w)
	}
	seen := map[string]bool{}
	var out []MessageEntry
	for _, e := range entries {
		message, err := template.ReadPublishesMessage(e)
		if err != nil {
			// Malformed records are skipped here — listing must show what is
			// resolvable; assembly is the surface that reports the record.
			continue
		}
		also, err := template.ReadAlsoPublishes(e)
		if err != nil {
			continue
		}
		for i, m := range append([]string{message}, also...) {
			if seen[m] {
				continue
			}
			seen[m] = true
			// The record's payload type types its publishes message only.
			contract := template.PascalCase(m)
			if i == 0 {
				contract = recordedContract(e.Values, m)
			}
			out = append(out, MessageEntry{
				Message:  m,
				Source:   messageSourceWorkspace,
				Type:     m,
				Contract: contract,
				Path:     e.Path,
			})
		}
	}
	sortMessageEntries(out)
	return out
}

// recordedContract is the payload type a publishing record names, else the
// PascalCase of its message, the name the templates derive.
func recordedContract(values map[string]any, message string) string {
	if t, ok := values[template.KeyPayloadType].(string); ok && t != "" {
		return t
	}
	return template.PascalCase(message)
}

// sortMessageEntries orders a merged list: registry messages by ref, then
// workspace messages by name — the stable order both table and JSON echo.
func sortMessageEntries(entries []MessageEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Source != entries[j].Source {
			return entries[i].Source == messageSourceRegistry
		}
		return entries[i].Message < entries[j].Message
	})
}

func init() {
	rootCmd.AddCommand(messageCmd)
}
