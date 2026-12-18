package template

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// PreparedCreate is a create run with everything resolved and nothing written:
// the manifest, the resolved values, the skeleton root, the release it came
// from, and the cleanup that removes the extracted library. RunCreate turns it
// into files on disk.
//
// It exists for callers that fetch the library themselves — the dashboard
// resolves one release for a whole form session and renders against that,
// where Create would re-resolve (and re-download) per request. The caller owns
// Cleanup and must call it once the run is done.
type PreparedCreate struct {
	// Template is the repo directory name of the requested template — what a
	// later re-fetch needs, as on CreateResult.
	Template string

	// Manifest is the template's parsed manifest.
	Manifest *Template

	// Values are the fully resolved render values.
	Values map[string]any

	// RenderValues are CreateOptions.RenderValues carried through: seen by
	// the render, never recorded.
	RenderValues map[string]any

	// SkeletonRoot is the extracted skeleton/ directory Render reads.
	SkeletonRoot string

	// RepoRoot is the extracted library root, so dependency renders find the
	// sibling templates of the same release.
	RepoRoot string

	// Owner, Repo and Version describe the library the template came from.
	Owner   string
	Repo    string
	Version string

	// Cleanup is retained for callers that hold a prepared create across a
	// session; the checkout lives in the shared cache, so it is a no-op.
	Cleanup func()
}

// PrepareCreate fetches the named template at the requested version (or
// latest) and resolves its values, stopping before any output is written —
// the first half of Create. Files and SetValues feed Resolve exactly as
// Create's --values and --set do; a nil prompter makes a missing required
// value the clean "missing required parameter(s)" error rather than a prompt.
func PrepareCreate(ctx context.Context, opts CreateOptions) (*PreparedCreate, error) {
	opts.applyDefaults()
	if err := validateTemplateName(opts.Template); err != nil {
		return nil, err
	}

	src, err := FetchSource(ctx, opts.sourceOpts())
	if err != nil {
		return nil, err
	}

	templateRoot, err := templateDir(src, src.Owner, src.Repo, opts.Template)
	if err != nil {
		return nil, err
	}

	tmpl, values, err := prepareCreateTemplate(ctx, templateRoot, opts)
	if err != nil {
		return nil, err
	}

	skelRoot := filepath.Join(templateRoot, templateSkeletonDir)
	if info, err := os.Stat(skelRoot); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("template %q is missing %s/ directory", opts.Template, templateSkeletonDir)
	}

	return &PreparedCreate{
		Template:     opts.Template,
		Manifest:     tmpl,
		Values:       values,
		RenderValues: opts.RenderValues,
		SkeletonRoot: skelRoot,
		RepoRoot:     filepath.Dir(templateRoot),
		Owner:        src.Owner,
		Repo:         src.Repo,
		Version:      src.Version,
		Cleanup:      func() {},
	}, nil
}

// RunCreate executes the second half of Create: render the skeleton into
// outputDir, process declared dependencies, record the scaffold, and return
// the machine-readable result. The prompter question is already settled —
// PrepareCreate resolved the values — so RunCreate never interacts.
func RunCreate(p *PreparedCreate, outputDir string, force bool, stderr io.Writer) (*CreateResult, error) {
	if outputDir == "" {
		return nil, errors.New("--out-dir is required")
	}
	if stderr == nil {
		stderr = io.Discard
	}

	rendered, err := withRenderValues(p.Manifest, p.Values, p.RenderValues)
	if err != nil {
		return nil, err
	}
	if err := renderCreateOutput(p.SkeletonRoot, p.Manifest, p.Template, outputDir, force, rendered); err != nil {
		return nil, err
	}
	fmt.Fprintf(stderr, "created %s from %s/%s@%s (template %s)\n", outputDir, p.Owner, p.Repo, p.Version, p.Template)

	// Dependencies come from the same library checkout, so they are always
	// version-locked to the component that declared them.
	depRecords, depResults, err := processDependencies(p.Manifest, rendered, outputDir, &depContext{
		repoRoot: p.RepoRoot,
		owner:    p.Owner,
		repo:     p.Repo,
		version:  p.Version,
		stderr:   stderr,
		visited:  map[string]bool{},
	}, 0)
	if err != nil {
		return nil, err
	}

	// The template field is the repo directory name (p.Template), not
	// p.Manifest.Metadata.Name — it is what a later re-fetch needs.
	if err := WriteScaffold(outputDir, Scaffold{
		SchemaVersion: ScaffoldSchemaVersion,
		Template:      p.Template,
		Owner:         p.Owner,
		Repo:          p.Repo,
		Version:       p.Version,
		Values:        p.Values,
		Role:          roleFromLabels(p.Manifest.Metadata.Labels),
		BlockKind:     blockKindFromLabels(p.Manifest.Metadata.Labels),
		DataFlow:      dataFlowFromLabels(p.Manifest.Metadata.Labels),
		DependsOn:     depRecords,
	}); err != nil {
		return nil, err
	}

	return buildCreateResult(outputDir, p.Manifest, p.Values, p.Owner, p.Repo, p.Version, depResults), nil
}
