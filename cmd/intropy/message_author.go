package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/integrio-intropy/intropy-cli/internal/authoring"
	"github.com/integrio-intropy/intropy-cli/internal/config"
	"github.com/spf13/cobra"
)

// The authoring half of the message commands. The registry owns the content
// format and every rule; these commands parse flags, send the content with
// the change to it, and write what comes back. They deliberately add no check
// of their own that the registry makes.

// contentFlags locate what every authoring command works with.
type contentFlags struct {
	registryPath, registryURL string
}

// contentRoot is the content folder an authoring command writes to.
func contentRoot(flagPath string) (string, error) {
	cfg, err := config.Load()
	if err != nil {
		return "", err
	}
	root, err := cfg.Resolve(config.Flags{RegistryPath: flagPath}).RequireRegistryPath()
	if err != nil {
		return "", newUsageErrorf("%v", err)
	}
	return root, nil
}

// openContent reads the content folder and the registry that knows its rules.
func openContent(o contentFlags) (root string, files authoring.Files, client *authoring.Client, err error) {
	if root, err = contentRoot(o.registryPath); err != nil {
		return "", nil, nil, err
	}
	url, err := registryURL(o.registryURL)
	if err != nil {
		return "", nil, nil, err
	}
	if client, err = newAuthoringClient(url); err != nil {
		return "", nil, nil, err
	}
	files, err = authoring.Read(root)
	return root, files, client, err
}

// changeContent sends a change, writes the files it results in, and lists
// them after what summary prints.
func changeContent(ctx context.Context, stderr io.Writer, o contentFlags, req authoring.Request, summary func(*authoring.Result)) error {
	root, files, client, err := openContent(o)
	if err != nil {
		return err
	}
	req.Files = files
	result, err := client.Do(ctx, req)
	if err != nil {
		return err
	}
	written, err := authoring.Write(root, result.Files)
	if err != nil {
		return err
	}
	summary(result)
	for _, f := range written {
		fmt.Fprintf(stderr, "wrote   %s\n", relToWorkdir(filepath.Join(root, filepath.FromSlash(f))))
	}
	// Warnings about other files are 'message check's to show.
	for _, i := range result.Issues {
		if slices.Contains(written, i.File) {
			fmt.Fprintf(stderr, "warning: %s: %s\n", i.File, i.Message)
		}
	}
	fmt.Fprintln(stderr, nextCommitContent)
	return nil
}

// refusedFor reports whether the registry refused a change for reason.
func refusedFor(err error, reason string) bool {
	var refused *authoring.RefusedError
	return errors.As(err, &refused) && refused.Reason == reason
}

const nextCommitContent = "next:   commit the change in the registry's content repository and have it reviewed"

// parseDate reads a flag value as a date, midnight UTC, or an RFC 3339
// timestamp. An empty value is nil: the flag was not given.
func parseDate(flag, value string) (*time.Time, error) {
	if value == "" {
		return nil, nil
	}
	for _, layout := range []string{time.DateOnly, time.RFC3339} {
		if t, err := time.Parse(layout, value); err == nil {
			return &t, nil
		}
	}
	return nil, newUsageErrorf("--%s %q is not a date\nwrite it as 2027-06-01, or as a timestamp such as 2027-06-01T12:00:00Z", flag, value)
}

// parseLabels reads repeated key=value flags. Label keys may hold colons,
// never an equals sign, so the first one separates.
func parseLabels(values []string) (map[string]string, error) {
	labels := map[string]string{}
	for _, v := range values {
		key, value, ok := strings.Cut(v, "=")
		if !ok || key == "" {
			return nil, newUsageErrorf("--label %q is not <key>=<value>", v)
		}
		if _, dup := labels[key]; dup {
			return nil, newUsageErrorf("--label %s is given twice", key)
		}
		labels[key] = value
	}
	return labels, nil
}

// readSchema reads the payload schema file --schema names.
func readSchema(path string) ([]byte, error) {
	if path == "" {
		return nil, newUsageErrorf("--schema is required: the JSON Schema or XSD of the message's payload")
	}
	doc, err := os.ReadFile(path)
	if err != nil {
		return nil, newUsageErrorf("read --schema: %v", err)
	}
	return doc, nil
}

// addContentFlags defines the flags every authoring command shares.
func addContentFlags(cmd *cobra.Command, o *contentFlags) {
	f := cmd.Flags()
	f.StringVar(&o.registryPath, "registry-path", "", flagUsageRegistryPath)
	f.StringVar(&o.registryURL, "registry-url", "", flagUsageRegistryURL)
	_ = cmd.MarkFlagDirname("registry-path")
}
