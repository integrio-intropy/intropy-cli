package template

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/template"
)

const tmplSuffix = ".tmpl"

// Render walks srcDir and writes results into destDir. Both path segments and
// file contents flow through text/template with sprig helpers. A .tmpl suffix
// on a file's basename triggers content rendering and is stripped from the
// destination path. Examples:
//   - skeleton/README.md.tmpl          → README.md   (contents rendered)
//   - skeleton/{{.Name}}/svc.go        → <Name>/svc.go (path rendered, contents copied)
//   - skeleton/{{.Name}}.http.tmpl     → <Name>.http (path and contents rendered)
//
// srcDir is the template's skeleton/ directory; the manifest lives outside
// this tree.
func Render(srcDir, destDir string, values map[string]any) error {
	return RenderFiltered(srcDir, destDir, values, nil)
}

// RenderFiltered is Render restricted to the paths the template's spec.files
// rules include. Rules are matched against the source path, and a rule that
// excludes a directory prunes it before anything inside is parsed — so a
// skeleton may carry files that are not even valid templates for the values in
// play. Passing no rules is exactly Render.
func RenderFiltered(srcDir, destDir string, values map[string]any, rules []FileRule) error {
	filter := newSkeletonFilter(rules, values)
	return filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		renders, err := filter.expand(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		if len(renders) == 0 {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		// A directory every element shares renders once per element to one
		// path; only files must land apart.
		var seen map[string]bool
		if !d.IsDir() {
			seen = map[string]bool{}
		}
		for _, v := range renders {
			renderedRel, err := renderSkeletonPath(rel, v, seen)
			if err != nil {
				return err
			}
			target := filepath.Join(destDir, strings.TrimSuffix(renderedRel, tmplSuffix))
			if d.IsDir() {
				if err := os.MkdirAll(target, 0o755); err != nil {
					return err
				}
				continue
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := info.Mode().Perm()
			if strings.HasSuffix(renderedRel, tmplSuffix) {
				err = renderTemplate(path, target, mode, v)
			} else {
				err = copyFile(path, target, mode)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// renderSkeletonPath renders one skeleton path for one value set, refusing
// an empty result and — across the renders of an expanded file, tracked in
// seen (nil for a directory) — two elements that would land on one file.
func renderSkeletonPath(rel string, values map[string]any, seen map[string]bool) (string, error) {
	renderedRel, err := renderPath(rel, values)
	if err != nil {
		return "", err
	}
	if renderedRel == "" {
		return "", fmt.Errorf("path %q rendered to empty string", rel)
	}
	if seen != nil {
		if seen[renderedRel] {
			return "", fmt.Errorf("path %q renders to %q for more than one list element", rel, renderedRel)
		}
		seen[renderedRel] = true
	}
	return renderedRel, nil
}

// FileOutcomeKind is what an update render decided about one destination
// file.
type FileOutcomeKind string

const (
	OutcomeCreated   FileOutcomeKind = "created"
	OutcomeUnchanged FileOutcomeKind = "unchanged"
	OutcomeUpdated   FileOutcomeKind = "updated"
	OutcomeConflict  FileOutcomeKind = "conflict"
)

// FileOutcome pairs a destination path (relative to the output directory,
// slash-separated) with the decision the update render made for it.
type FileOutcome struct {
	Path    string          `json:"path"`
	Outcome FileOutcomeKind `json:"outcome"`
}

// RenderUpdateOptions controls RenderUpdate.
type RenderUpdateOptions struct {
	// Force turns a conflict into an update: the differing file is
	// overwritten.
	Force bool
	// SkipConflicts writes the other files even when some conflict, for a
	// caller that only fills in what is absent. Without it, one conflict
	// means nothing is written.
	SkipConflicts bool
	// DryRun computes outcomes without persisting anything.
	DryRun bool
	// Baseline, when set, is the value set the destination was last
	// rendered from. A file matching the baseline render differs from the
	// merged render only by the update itself, so it is updated; a file
	// matching neither is a genuine divergence (a hand edit or drift) and
	// conflicts. Without a baseline every differing file conflicts.
	Baseline map[string]any
}

// RenderUpdate is RenderFiltered with per-file outcomes instead of
// unconditional overwrite: rendering produces bytes first, then each file is
// classified against the destination — absent is created, identical to the
// merged render is unchanged, identical to the baseline render is updated,
// and anything else is a conflict (or, with Force, an update). Every file is
// classified before any is written: nothing is written on dry-run, on a render
// error, or when a file conflicts (unless SkipConflicts), so a caller can
// refuse a divergent tree without leaving a partial render behind. The
// destination is not subjected to the create flow's non-empty refusal:
// updating means rendering into a directory that already holds a project.
func RenderUpdate(srcDir, destDir string, values map[string]any, rules []FileRule, opts RenderUpdateOptions) ([]FileOutcome, error) {
	filter := newSkeletonFilter(rules, values)
	var baseFilter *skeletonFilter
	if opts.Baseline != nil {
		baseFilter = newSkeletonFilter(rules, opts.Baseline)
	}
	var outcomes []FileOutcome
	var dirs []string
	var writes []pendingWrite
	conflicted := false
	err := filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		renders, err := filter.expand(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		if len(renders) == 0 {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		// A directory every element shares renders once per element to one
		// path; only files must land apart.
		var seen map[string]bool
		if !d.IsDir() {
			seen = map[string]bool{}
		}
		for _, v := range renders {
			renderedRel, err := renderSkeletonPath(rel, v, seen)
			if err != nil {
				return err
			}
			outRel := filepath.ToSlash(strings.TrimSuffix(renderedRel, tmplSuffix))
			target := filepath.Join(destDir, filepath.FromSlash(outRel))
			if d.IsDir() {
				dirs = append(dirs, target)
				continue
			}
			outcome, content, err := classifyFile(path, rel, renderedRel, target, v, baseFilter, opts.Force)
			if err != nil {
				return err
			}
			switch outcome {
			case OutcomeConflict:
				conflicted = true
			case OutcomeCreated, OutcomeUpdated:
				info, err := os.Stat(path)
				if err != nil {
					return err
				}
				writes = append(writes, pendingWrite{target: target, mode: info.Mode().Perm(), content: content})
			}
			outcomes = append(outcomes, FileOutcome{Path: outRel, Outcome: outcome})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if opts.DryRun || (conflicted && !opts.SkipConflicts) {
		return outcomes, nil
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	for _, w := range writes {
		if err := writeAtomically(w.target, w.mode, func(out io.Writer) error {
			_, err := out.Write(w.content)
			return err
		}); err != nil {
			return nil, err
		}
	}
	return outcomes, nil
}

// pendingWrite is a file an update render decided to write.
type pendingWrite struct {
	target  string
	mode    os.FileMode
	content []byte
}

// classifyFile decides one rendered destination file's outcome and returns
// the bytes it renders to. It writes nothing.
func classifyFile(path, rel, renderedRel, target string, values map[string]any, baseFilter *skeletonFilter,
	force bool) (FileOutcomeKind, []byte, error) {
	merged, err := renderFileBytes(path, renderedRel, values)
	if err != nil {
		return "", nil, err
	}
	// A baseline render that fails (an older record missing a value the
	// template needs) is unknown, not an error: the strict comparison
	// below then decides, conservatively.
	baseline, baselineKnown := baselineBytes(path, rel, renderedRel, baseFilter)
	existing, err := os.ReadFile(target)
	if err != nil && !os.IsNotExist(err) {
		return "", nil, err
	}
	switch {
	case err != nil:
		return OutcomeCreated, merged, nil
	case bytes.Equal(existing, merged):
		return OutcomeUnchanged, merged, nil
	case baselineKnown && bytes.Equal(existing, baseline):
		return OutcomeUpdated, merged, nil
	case !force:
		return OutcomeConflict, merged, nil
	default:
		return OutcomeUpdated, merged, nil
	}
}

// baselineBytes renders the baseline's version of one destination file: the
// baseline render of the same skeleton path that lands on the same file. An
// expanded path's elements are matched by where they land, not by position,
// so reordering a list never reads as a divergence.
func baselineBytes(path, rel, renderedRel string, baseFilter *skeletonFilter) ([]byte, bool) {
	if baseFilter == nil {
		return nil, false
	}
	renders, err := baseFilter.expand(filepath.ToSlash(rel))
	if err != nil {
		return nil, false
	}
	for _, v := range renders {
		baseRel, err := renderPath(rel, v)
		if err != nil || baseRel != renderedRel {
			continue
		}
		if b, err := renderFileBytes(path, renderedRel, v); err == nil {
			return b, true
		}
	}
	return nil, false
}

// renderFileBytes produces the bytes one skeleton file lands as: rendered
// for a .tmpl source, copied verbatim otherwise.
func renderFileBytes(src, renderedRel string, values map[string]any) ([]byte, error) {
	raw, err := os.ReadFile(src)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(renderedRel, tmplSuffix) {
		return raw, nil
	}
	t, err := template.New(filepath.Base(src)).
		Funcs(templateFuncs()).
		Option("missingkey=error").
		Parse(string(raw))
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", src, err)
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, values); err != nil {
		return nil, fmt.Errorf("render %s: %w", src, err)
	}
	return buf.Bytes(), nil
}

func renderPath(rel string, values map[string]any) (string, error) {
	if !strings.Contains(rel, "{{") {
		return rel, nil
	}
	t, err := template.New("path").
		Funcs(templateFuncs()).
		Option("missingkey=error").
		Parse(rel)
	if err != nil {
		return "", fmt.Errorf("parse path %q: %w", rel, err)
	}
	var buf strings.Builder
	if err := t.Execute(&buf, values); err != nil {
		return "", fmt.Errorf("render path %q: %w", rel, err)
	}
	return buf.String(), nil
}

func renderTemplate(src, dst string, mode os.FileMode, values map[string]any) error {
	raw, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	t, err := template.New(filepath.Base(src)).
		Funcs(templateFuncs()).
		Option("missingkey=error").
		Parse(string(raw))
	if err != nil {
		return fmt.Errorf("parse %s: %w", src, err)
	}
	return writeAtomically(dst, mode, func(w io.Writer) error {
		if err := t.Execute(w, values); err != nil {
			return fmt.Errorf("render %s: %w", src, err)
		}
		return nil
	})
}

func copyFile(src, dst string, mode os.FileMode) error {
	return writeAtomically(dst, mode, func(w io.Writer) error {
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		_, err = io.Copy(w, in)
		return err
	})
}

func writeAtomically(dst string, mode os.FileMode, write func(io.Writer) error) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(dst)+"-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := write(tmp); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	committed = true
	return nil
}
