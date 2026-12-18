package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/integrio-intropy/intropy-cli/internal/contracts"
	"github.com/integrio-intropy/intropy-cli/internal/template"
)

// defaultContractsDir is the folder `message add` pins into when the system
// has no contracts project yet: the name the template library gives it, so
// the first `int create` scaffolds the project around the pins.
const defaultContractsDir = "Contracts"

// contractsProject finds the system's contracts project under the system
// folder: the one shared-library record, else a folder that holds only
// pins (`message add` before the project is scaffolded). None, or several
// shared libraries, is no answer.
func contractsProject(systemDir string) string {
	entries, _ := template.ListScaffolds(systemDir)
	found := ""
	for _, e := range entries {
		if e.Role != template.RoleSharedLibrary {
			continue
		}
		if found != "" {
			return ""
		}
		found = e.Path
	}
	if found != "" {
		return found
	}
	if dir := filepath.Join(systemDir, defaultContractsDir); contracts.PinsOnly(dir) {
		return dir
	}
	return ""
}

// relToWorkdir shows path relative to the working directory when it lies
// under it, as the user typed the paths they scaffolded into.
func relToWorkdir(path string) string {
	wd, err := os.Getwd()
	if err != nil {
		return path
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	if rel, err := filepath.Rel(wd, abs); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return path
}

// checkSystemFolder refuses a directory that is not a system folder, the
// directory 'int create' takes as the system of the components it
// scaffolds: their parent. A system folder holds its components, host and
// contracts project as direct children, at most one host and one contracts
// project; an empty folder is a new system. Pins anywhere else would land
// where no component looks for them.
func checkSystemFolder(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if _, project, err := template.FindScaffold(dir); err == nil {
		what := "is inside the scaffolded project " + relToWorkdir(project)
		if project == abs {
			what = "is a scaffolded project"
		}
		return newUsageErrorf("%s %s, not a system folder\nrun it from the system folder that holds the components: %s", dir, what, relToWorkdir(filepath.Dir(project)))
	}
	entries, _ := template.ListScaffolds(dir)
	hosts, libraries := 0, 0
	for _, e := range entries {
		p, err := filepath.Abs(e.Path)
		if err != nil {
			return err
		}
		if filepath.Dir(p) != abs {
			return newUsageErrorf("%s is not a system folder: %s is not one of its direct children\nrun it from the system folder that holds the components", dir, relToWorkdir(e.Path))
		}
		switch e.Role {
		case template.RoleSystemHost:
			hosts++
		case template.RoleSharedLibrary:
			libraries++
		}
	}
	if hosts > 1 || libraries > 1 {
		return newUsageErrorf("%s is not a system folder: it holds %d system hosts and %d contracts projects, a system one of each", dir, hosts, libraries)
	}
	return nil
}
