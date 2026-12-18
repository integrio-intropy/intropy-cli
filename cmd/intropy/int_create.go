package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/huandu/xstrings"
	"github.com/integrio-intropy/intropy-cli/internal/config"
	"github.com/integrio-intropy/intropy-cli/internal/system"
	"github.com/integrio-intropy/intropy-cli/internal/template"
	"github.com/spf13/cobra"
)

type createFlags struct {
	outDir          string
	output          string
	name            string
	templateVersion string
	templateRepo    string
	values          []string
	sets            []string
	force           bool
	noInput         bool
	subscribe       string
	// publishes are the messages the component publishes: the first types
	// its pipeline, the rest it also publishes on the same topic.
	publishes []string
}

// publishedMessage is the message the component's pipeline is typed by, the
// first --publishes; empty without one.
func (f createFlags) publishedMessage() string {
	if len(f.publishes) == 0 {
		return ""
	}
	return f.publishes[0]
}

// alsoPublished are the further --publishes messages.
func (f createFlags) alsoPublished() []string {
	if len(f.publishes) < 2 {
		return nil
	}
	return f.publishes[1:]
}

var intCreateFlags createFlags

var intCreateCmd = &cobra.Command{
	Use:   "create <template>",
	Short: "Create a new integration",
	Long: "Scaffold a new integration from the official Intropy template library. The positional argument selects which template subdirectory to render (e.g. 'hello-world'). Use --subscribes with message-capable consuming templates, or --publishes with producing templates, to write the scaffold record's scalar message wiring.\n\n" +
		"The message resolves locally, never against a registry: a registry message the system pins in its contracts project's contracts.lock.json, else a component in the workspace that publishes it. " +
		"A --subscribes message found in neither fails; pin a registry message first with 'intropy message add <message>'. " +
		"Subscribing to another system's message also needs the topic its publisher uses: --set channel=<topic>. " +
		"A --publishes message found in neither declares a new internal message.",
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		sets, err := template.ParseSets(intCreateFlags.sets)
		if err != nil {
			return err
		}
		if intCreateFlags.output != "" && intCreateFlags.output != "json" {
			return newUsageErrorf("invalid output format %q (allowed: json)", intCreateFlags.output)
		}
		outputJSON := ""
		if intCreateFlags.output == "json" {
			outputJSON = "-"
		}
		// With no --name the output dir falls to the resolved values: a
		// template with a "name" parameter gets the kebab-cased value, the
		// same convention --name itself defaults by.
		skipOutDir := intCreateFlags.outDir == "" && intCreateFlags.name == ""
		outputDir, err := resolveCreateName(intCreateFlags.name, intCreateFlags.outDir, sets)
		if err != nil {
			return err
		}
		owner, repo, err := resolveTemplateRepo(intCreateFlags.templateRepo)
		if err != nil {
			return err
		}
		stderr := cmd.ErrOrStderr()
		if intCreateFlags.subscribe != "" && len(intCreateFlags.publishes) > 0 {
			return newUsageErrorf("cannot combine --subscribes with --publishes (one component is one direction)")
		}
		if skipOutDir {
			out, err := deriveOutDir(cmd.Context(), template.CreateOptions{
				Template:         args[0],
				Version:          intCreateFlags.templateVersion,
				SetValues:        sets,
				Files:            intCreateFlags.values,
				NoInput:          intCreateFlags.noInput,
				Stdin:            cmd.InOrStdin(),
				Stdout:           cmd.OutOrStdout(),
				Stderr:           cmd.ErrOrStderr(),
				UserAgent:        userAgent(),
				Owner:            owner,
				Repo:             repo,
				SubscribeMessage: intCreateFlags.subscribe,
				PublishesMessage: intCreateFlags.publishedMessage(),
				AlsoPublishes:    intCreateFlags.alsoPublished(),
			})
			if err != nil {
				return usageIfMessageGateError(err)
			}
			outputDir = out
		}
		facts, warnings := system.LoadWorkspaceFacts(workspaceRootOf(outputDir))
		for _, w := range warnings {
			printWarning(stderr, w)
		}
		seedOrganization(facts)
		ctx, cancel := commandContext(cmd)
		defer cancel()
		message, direction := intCreateFlags.subscribe, template.MessageDirectionSubscribe
		if len(intCreateFlags.publishes) > 0 {
			message, direction = intCreateFlags.publishedMessage(), template.MessageDirectionPublish
		}
		for _, also := range intCreateFlags.alsoPublished() {
			// Each is a message the system host declares: say whether the
			// system pins it, as for the first.
			if _, err := resolveMessageOrigin(stderr, also, template.MessageDirectionPublish, workspaceRootOf(outputDir), facts); err != nil {
				return err
			}
		}
		origin, err := resolveMessageOrigin(stderr, message, direction, workspaceRootOf(outputDir), facts)
		if err != nil {
			return err
		}
		if err := origin.requireChannel(sets); err != nil {
			return err
		}
		fixed, err := origin.fixedValues(sets)
		if err != nil {
			return err
		}
		if _, err := template.Create(ctx, template.CreateOptions{
			Template:         args[0],
			OutputDir:        outputDir,
			Version:          intCreateFlags.templateVersion,
			SetValues:        sets,
			Files:            intCreateFlags.values,
			Force:            intCreateFlags.force,
			NoInput:          intCreateFlags.noInput,
			OutputJSON:       outputJSON,
			Stdin:            cmd.InOrStdin(),
			Stdout:           cmd.OutOrStdout(),
			Stderr:           stderr,
			UserAgent:        userAgent(),
			Owner:            owner,
			Repo:             repo,
			Facts:            facts,
			SubscribeMessage: intCreateFlags.subscribe,
			PublishesMessage: intCreateFlags.publishedMessage(),
			AlsoPublishes:    intCreateFlags.alsoPublished(),
			RenderValues:     origin.renderValues(),
			FixedValues:      fixed,
		}); err != nil {
			return usageIfMessageGateError(err)
		}
		return nil
	},
}

// seedOrganization feeds the resolved config's organization into the
// facts as the ambient default. A workspace whose records already agree
// on an organization keeps its own — specific beats ambient. A config
// that cannot be read contributes nothing rather than failing the
// create: a missing config file is the common case, and the prompt is
// the fallback the fact would have spared.
func seedOrganization(facts *template.WorkspaceFacts) {
	cfg, err := config.Load()
	if err != nil {
		return
	}
	facts.SetOrganization(cfg.Resolve(config.Flags{}).Organization)
}

// workspaceRootOf derives the directory whose scaffold records feed
// prompt-time suggestions: the parent of the output directory, which is
// where a flat workspace keeps the new component's siblings.
func workspaceRootOf(outputDir string) string {
	if outputDir == "" {
		return "."
	}
	return filepath.Dir(outputDir)
}

// printWarning reports a workspace-scan issue without failing the create —
// a malformed sibling record must not block scaffolding a new component.
func printWarning(stderr io.Writer, w error) {
	fmt.Fprintf(stderr, "warning: %v\n", w)
}

// resolveCreateName folds the -n shorthand into the set map and derives the
// output dir. -n is sugar for --set name=<v>; it also defaults the output
// dir to the kebab-cased name when -o is absent — the same normalization
// sys create applies, so a name and its kebab form are one component.
func resolveCreateName(name, output string, sets map[string]any) (string, error) {
	if name == "" {
		return output, nil
	}
	if _, ok := sets["name"]; ok {
		return "", newUsageErrorf("cannot combine --name with --set name= (they conflict)")
	}
	sets["name"] = name
	if output == "" {
		output = xstrings.ToKebabCase(name)
	}
	return output, nil
}

// deriveOutDir runs the create far enough to resolve values and returns
// the kebab-cased "name" value — the directory convention for runs that
// name neither --name nor --out-dir. A template with no "name" parameter
// leaves the run with nothing to derive from, the usage error --out-dir
// would have spared.
func deriveOutDir(ctx context.Context, opts template.CreateOptions) (string, error) {
	prep, err := template.PrepareCreate(ctx, opts)
	if err != nil {
		return "", err
	}
	defer prep.Cleanup()
	name, ok := prep.Values["name"].(string)
	if !ok || name == "" {
		return "", newUsageErrorf("--out-dir is required (template %q declares no 'name' parameter to derive it from)", opts.Template)
	}
	return xstrings.ToKebabCase(name), nil
}

func init() {
	f := intCreateCmd.Flags()
	f.StringVarP(&intCreateFlags.outDir, "out-dir", "o", "", "destination directory (defaults to the kebab-cased name)")
	f.StringVar(&intCreateFlags.output, "output", "", flagUsageOutputJSONOnly)
	_ = intCreateCmd.MarkFlagDirname("out-dir")
	f.StringVarP(&intCreateFlags.name, "name", "n", "", "integration name; sets the template's 'name' parameter; without --out-dir, the output directory is its kebab-cased form")
	f.StringVar(&intCreateFlags.templateVersion, "template-version", "", flagUsageTemplateVer)
	f.StringVar(&intCreateFlags.templateRepo, "template-repo", "", flagUsageTemplateRepo)
	f.StringArrayVarP(&intCreateFlags.values, "values", "f", nil, "values file in YAML/JSON (repeatable; use - to read one doc from stdin)")
	f.StringArrayVarP(&intCreateFlags.sets, "set", "s", nil, "set a value as key=value (repeatable)")
	f.BoolVar(&intCreateFlags.force, "force", false, "allow rendering into a non-empty output directory")
	f.BoolVar(&intCreateFlags.noInput, "no-input", false, flagUsageNoInput)
	f.StringVar(&intCreateFlags.subscribe, "subscribes", "", flagUsageSubscribe)
	// --subscribe is the pre-2.1 spelling, kept as a hidden alias so existing
	// scripts keep working while they move to --subscribes.
	f.StringVar(&intCreateFlags.subscribe, "subscribe", "", flagUsageSubscribe)
	_ = f.MarkDeprecated("subscribe", "use --subscribes instead")
	f.StringArrayVar(&intCreateFlags.publishes, "publishes", nil, flagUsagePublishes)
	intCmd.AddCommand(intCreateCmd)
}

// usageIfMessageGateError maps invalid message-flag/template combinations
// to usage errors so they exit 2, not 1.
func usageIfMessageGateError(err error) error {
	if errors.Is(err, template.ErrNoMessageParameters) ||
		errors.Is(err, template.ErrSubscribeMessageConflict) ||
		errors.Is(err, template.ErrMessageParameterConflict) ||
		errors.Is(err, template.ErrMessageDirection) ||
		errors.Is(err, template.ErrMessageFlagsExclusive) ||
		errors.Is(err, template.ErrNoAlsoPublishes) {
		return newUsageErrorf("%v", err)
	}
	return err
}
