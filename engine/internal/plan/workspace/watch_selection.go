package workspace

// The checks `loadwise perf|rel|a11y --watch` makes of its project before it starts (source-watch-command.ts).

import (
	"slices"

	planfiles "github.com/loadwise-dev/loadwise/engine/internal/plan/files"
)

// ResolveProjectConfig is resolveConfig of covering-config.ts: the config a -p input names.
func ResolveProjectConfig(cwd, input string) (config string, err error) {
	p := newPlanner(cwd, Options{Directories: planfiles.NewWorkingTree().Directories()})
	err = run(func() { config = p.resolveConfig(input) })
	return config, err
}

// RequireOneProject is requireOneProject: a watch follows one project config, so a monorepo root that would scan
// several packages is refused. The notes say which packages hold sources no config covers.
func RequireOneProject(cwd, project string, selectors []string) (notes []string, err error) {
	p := newPlanner(cwd, Options{Project: project, Workspaces: selectors, Directories: planfiles.NewWorkingTree().Directories()})
	p.notes = &notes
	err = run(func() { p.requireOneProject(resolveFrom(p.cwd, project), selectors) })
	return notes, err
}

func (p *planner) requireOneProject(directory string, selectors []string) {
	if !p.fs.isDirectory(directory) {
		if len(selectors) > 0 {
			throw("--workspace needs a monorepo directory.")
		}
		return
	}
	if len(selectors) == 0 && p.projectConfig(directory, nil) != "" {
		return
	}
	discovered := p.discoverWorkspaces(directory, selectors)
	p.workspaceBoundaries = discovered.boundaries
	selectedDirectories := []string{}
	for _, found := range discovered.packages {
		selectedDirectories = append(selectedDirectories, found.Directory.Directory)
	}
	for _, found := range discovered.withoutConfig {
		selectedDirectories = append(selectedDirectories, found.Directory)
	}
	chosen := len(discovered.packages) > 0
	unchecked := []selection{}
	for _, found := range discovered.withoutConfig {
		coverage := p.workspacePackageCoverage(found.Directory, selectedDirectories, p.listFiles)
		chosen = chosen || len(coverage.sources) > 0 || len(coverage.configs) > 0
		if len(coverage.skippedSources) > 0 {
			unchecked = append(unchecked, selection{Directory: found, skippedSources: slices.Clone(coverage.skippedSources),
				container: coverage.container})
		}
	}
	p.noteUncheckedWorkspaces(unchecked)
	if chosen {
		throw("--watch needs one project config, not a monorepo.")
	}
	if len(selectors) > 0 {
		throw("--workspace found no workspace package with JavaScript or TypeScript.")
	}
}
