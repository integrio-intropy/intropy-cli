package main

import (
	"context"
	"sort"

	"github.com/integrio-intropy/intropy-cli/internal/authoring"
	"github.com/integrio-intropy/intropy-cli/internal/config"
	"github.com/integrio-intropy/intropy-cli/internal/template"
	"github.com/integrio-intropy/intropy-cli/internal/xregistry"
	"github.com/spf13/cobra"
)

// messageCmd groups the message surface: authoring in a working tree of the
// registry's content, and discovery over the registry and the workspace's
// scaffold records. Pins belong to the system: `int create` and `sys update`.
var messageCmd = &cobra.Command{
	Use:   "message",
	Short: "Define and discover messages",
	Long: "Define and discover messages. 'message create', 'version' and 'deprecate' write to a working tree of the registry's content (--registry-path or registryPath) and 'message check' verifies it; none of them commits or publishes. " +
		"'message list' and 'message show' read the registry and the messages the workspace's scaffold records declare. A system pins a message when a component uses it ('int create'), and moves the pin with 'sys update --message'. " +
		"The registry at --registry-url or registryUrl is what is read, and what applies its rules to a change; it stores none of what the authoring commands send.",
}

// registryReader picks what a message command reads: the registry, or with
// --registry-path the content in a folder as the registry would serve it.
// That takes the registry too: it is what builds content. A configured
// registryPath is not read by itself, so unpublished edits never pass for the
// registry's contracts.
func registryReader(flagPath, flagURL string) (xregistry.Reader, error) {
	url, err := registryURL(flagURL)
	if err != nil {
		return nil, err
	}
	if flagPath == "" {
		return newXRegistryClient(url)
	}
	client, err := newAuthoringClient(url)
	if err != nil {
		return nil, err
	}
	return xregistry.NewDocument(flagPath, func(ctx context.Context) ([]byte, error) {
		files, err := authoring.Read(flagPath)
		if err != nil {
			return nil, err
		}
		result, err := client.Do(ctx, authoring.Request{Operation: authoring.OpExport, Files: files})
		if err != nil {
			return nil, err
		}
		return result.Export, nil
	}), nil
}

// registryURL layers the --registry-url flag over the config. An unconfigured
// registry is a usage error naming every way to set it; there is no guessed
// default.
func registryURL(flagURL string) (string, error) {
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

func newXRegistryClient(url string) (*xregistry.Client, error) {
	token, err := registryToken(url)
	if err != nil {
		return nil, err
	}
	return xregistry.New(url, xregistry.WithUserAgent(userAgent()), xregistry.WithToken(token))
}

func newAuthoringClient(url string) (*authoring.Client, error) {
	token, err := registryToken(url)
	if err != nil {
		return nil, err
	}
	return authoring.New(url, userAgent(), token)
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
