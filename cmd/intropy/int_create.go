package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"time"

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
	// local declares the messages private to the system.
	local                     bool
	registryURL, registryPath string
}

// messageRefs parses the messages the component uses, the one its pipeline
// is typed by first, and their direction.
func (f createFlags) messageRefs() ([]messageRef, string, error) {
	flag, values, direction := "--publishes", f.publishes, template.MessageDirectionPublish
	if f.subscribe != "" {
		if len(values) > 0 {
			return nil, "", newUsageErrorf("cannot combine --subscribes with --publishes (one component is one direction)")
		}
		flag, values, direction = "--subscribes", []string{f.subscribe}, template.MessageDirectionSubscribe
	}
	if f.local && len(values) == 0 {
		return nil, "", newUsageErrorf("--local needs --publishes or --subscribes: it declares their messages private to the system")
	}
	refs := make([]messageRef, len(values))
	for i, v := range values {
		ref, err := parseMessageRef(flag, v)
		if err != nil {
			return nil, "", err
		}
		refs[i] = ref
	}
	return refs, direction, nil
}

// messageOptions are refs as the template flow takes them.
func messageOptions(refs []messageRef, direction string) (subscribe, publish string, also []string) {
	if len(refs) == 0 {
		return "", "", nil
	}
	if direction == template.MessageDirectionSubscribe {
		return refs[0].name, "", nil
	}
	for _, r := range refs[1:] {
		also = append(also, r.name)
	}
	return "", refs[0].name, also
}

var intCreateFlags createFlags

var intCreateCmd = &cobra.Command{
	Use:   "create <template>",
	Short: "Create a new integration",
	Long: "Scaffold a new integration from the official Intropy template library. The positional argument selects which template subdirectory to render (e.g. 'hello-world'). Use --subscribes with message-capable consuming templates, or --publishes with producing templates, to write the scaffold record's scalar message wiring.\n\n" +
		"A message the system already pins or declares is used as it is, without reading the registry. Otherwise it comes from the registry: its default schema version, or <message>@<version>, is pinned in the contracts project's contracts.lock.json, and the schema stored beside it. " +
		"A message the registry does not hold fails; --local declares one private to the system instead, with a hand-written contract. " +
		"A registry message's topic is the id of its message group, unless --set topic=<topic> names another. " +
		"--registry-path pins from a content folder, as the registry would serve it.",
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
		refs, direction, err := intCreateFlags.messageRefs()
		if err != nil {
			return err
		}
		subscribe, publish, also := messageOptions(refs, direction)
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
				SubscribeMessage: subscribe,
				PublishesMessage: publish,
				AlsoPublishes:    also,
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
		resolver := &messageResolver{
			stderr:    stderr,
			systemDir: workspaceRootOf(outputDir),
			facts:     facts,
			source:    newPinSource(intCreateFlags.registryPath, intCreateFlags.registryURL),
			local:     intCreateFlags.local,
			now:       time.Now(),
		}
		var origin *messageOrigin
		var origins []*messageOrigin
		for i, ref := range refs {
			contract := ""
			if i == 0 {
				contract, _ = sets[template.KeyPayloadType].(string)
			}
			o, err := resolver.resolve(ctx, ref, direction, contract)
			if err != nil {
				return err
			}
			origins = append(origins, o)
			origin = origins[0]
		}
		fixed, err := origin.fixedValues(sets)
		if err != nil {
			return err
		}
		var defaults map[string]any
		if topic := resolver.defaultTopic(origin); topic != "" {
			defaults = map[string]any{template.KeyTopic: topic}
		}
		created, err := template.Create(ctx, template.CreateOptions{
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
			SubscribeMessage: subscribe,
			PublishesMessage: publish,
			AlsoPublishes:    also,
			RenderValues:     origin.renderValues(),
			FixedValues:      fixed,
			Defaults:         defaults,
			OnManifest:       refuseChannel(sets),
		})
		if err != nil {
			return usageIfMessageGateError(err)
		}
		// After the component, so a create that fails leaves no pin behind.
		if err := resolver.writePins(origins); err != nil {
			return fmt.Errorf("the component is created, but its messages are not pinned: %w", err)
		}
		if slices.ContainsFunc(origins, func(o *messageOrigin) bool { return o.pin != nil }) {
			warnUnpublished(stderr, intCreateFlags.registryPath)
		}
		topic, _ := created.Values[template.KeyChannel].(string)
		reportTopic(stderr, origins, topic)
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
	f.BoolVar(&intCreateFlags.local, "local", false, "declare the messages private to this system instead of pinning them from the registry")
	f.StringVar(&intCreateFlags.registryURL, "registry-url", "", flagUsageRegistryURL)
	f.StringVar(&intCreateFlags.registryPath, "registry-path", "", flagUsageReadRegistryPath)
	_ = intCreateCmd.MarkFlagDirname("registry-path")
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
