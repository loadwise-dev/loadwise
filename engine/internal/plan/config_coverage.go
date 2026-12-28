package plan

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// A directory scan can include independent projects outside the root include
// patterns. Keep their compiler options, while honoring excludes at every level.
type sourceProject struct {
	parent   *sourceProject
	config   string
	parsed   *tsconfig.Parsed
	excludes func(string) bool
	roots    map[string]bool
	inputs   []string
}

func (run *sourceRun) sourceProject(directory, scope string, folders map[string]*sourceProject, known map[string][]string) *sourceProject {
	if cached, ok := folders[directory]; ok {
		return cached
	}
	var parent *sourceProject
	if directory != scope && directory != filepath.Dir(directory) {
		parent = run.sourceProject(filepath.Dir(directory), scope, folders, known)
		// Never open a nested config inside a directory the parent excludes.
		for current := parent; current != nil; current = current.parent {
			if current.parsed == nil || current.excludes(directory) {
				folders[directory] = current
				return current
			}
		}
	}
	// A project reference may name tsconfig.app.json or any other config.
	// Apply the exclusions of all visited configs in this folder.
	configs := known[fileKey(directory)]
	discovered := len(configs) == 0
	if discovered {
		for _, name := range []string{"tsconfig.json", "jsconfig.json"} {
			config := filepath.Join(directory, name)
			if run.fileExists(config) {
				configs = append(configs, config)
				break
			}
		}
	} else {
		slices.Sort(configs)
	}
	for _, config := range configs {
		project := &sourceProject{parent: parent, config: config}
		parent = project
		result := run.parseConfig(config)
		if result.err != nil || len(result.parsed.BrokenConfigs()) > 0 {
			continue
		}
		project.parsed = result.parsed
		project.excludes = project.parsed.ExclusionFilter(directory, run.host.UseCaseSensitiveFileNames())
		if discovered {
			project.roots = map[string]bool{}
			for _, file := range project.parsed.FileNames {
				project.roots[run.resolvedKey(file)] = true
			}
		}
	}
	folders[directory] = parent
	return parent
}

func (run *sourceRun) eligibleOutsideProject(project *sourceProject, file string) bool {
	var broken *sourceProject
	for current := project; current != nil; current = current.parent {
		if current.parsed == nil {
			broken = current
		} else if current.excludes(file) {
			return false
		}
	}
	if broken != nil {
		reason := system.TerminalSafe("Could not determine exclusions from " + run.relativeToWorkingDirectory(broken.config) + ".")
		skipped := model.SkippedFile{File: run.relativeToWorkingDirectory(file), Reason: reason}
		coveragenotes.RecordSkippedFile(childSink{run}, run.skipped, skipped, system.TerminalSafe("Skipped "+skipped.File+". "+reason))
		return false
	}
	return true
}

type projectLookup func(scope, file string) (*sourceProject, bool)

// A loose source belongs to its enclosing workspace. A package with its own
// manifest is a separate project unless the workspace explicitly includes it.
func (run *sourceRun) workspaceAllows(directory string, boundaries map[string]bool) bool {
	key := fileKey(directory)
	if included, known := boundaries[key]; known {
		return included
	}
	parent := filepath.Dir(directory)
	included := directory != parent && !run.fileExists(filepath.Join(directory, "package.json")) && run.workspaceAllows(parent, boundaries)
	boundaries[key] = included
	return included
}

// Share ownership and exclusion decisions across both fallback passes. Snapshot
// visited configs before parsing any extra ones, so their roots stay distinct.
func (run *sourceRun) projectLookup() projectLookup {
	source := run.source
	if len(source.Entries) == 0 || (source.Workspace == nil && source.Entries[0].Explicit) {
		return nil
	}
	folders := map[string]*sourceProject{}
	known := map[string][]string{}
	for config := range run.parsed {
		directory := fileKey(filepath.Dir(config))
		known[directory] = append(known[directory], config)
	}
	boundaries := maps.Clone(source.WorkspaceBoundaries)
	return func(scope, file string) (*sourceProject, bool) {
		directory := filepath.Dir(file)
		if boundaries != nil && !run.workspaceAllows(directory, boundaries) {
			return nil, false
		}
		if source.Workspace == nil {
			scope = filepath.Dir(source.Entries[0].Config)
		}
		project := run.sourceProject(directory, scope, folders, known)
		return project, run.eligibleOutsideProject(project, file)
	}
}

// outsideProjects reuses the source inventory after the configured programs.
func (run *sourceRun) outsideProjects(filesIn func(string) []string, swept map[string]bool, lookup projectLookup) []string {
	source := run.source
	if lookup == nil {
		return nil
	}
	scopes := source.StandaloneScope
	if scopes == nil {
		scopes = []string{scopeOr(source.Entries[0].Scope, source.Directory)}
	}
	for _, file := range source.StandaloneExcluded {
		swept[file] = true
	}
	for _, skipped := range run.skipped.Entries {
		swept[filepath.Join(run.cwd, skipped.File)] = true
	}
	var standalone []string
	var projects []*sourceProject
	var names []string
	count := 0
	for _, scope := range scopes {
		for _, relative := range filesIn(scope) {
			if !isImplementationFile(relative) {
				continue
			}
			isJS := strings.ContainsAny(filepath.Ext(relative), "jJ")
			if isJS && perfanalysis.IsJavaScriptToolConfig(relative) {
				continue
			}
			file := filepath.Join(scope, relative)
			if swept[file] || run.isScanned(file) || (run.onlyFiles != nil && !run.onlyFiles(file)) ||
				sharedmisc.IsGeneratedPath(relative) || sharedmisc.IsVendoredMinified(relative) {
				continue
			}
			project, eligible := lookup(scope, file)
			if !eligible {
				continue
			}
			// A companion jsconfig can suppress the initial JS fallback.
			if isJS && run.scopesWithoutJs.Has(scope) && project != nil && project.roots == nil {
				continue
			}
			swept[file] = true
			count++
			const maxNames = 3
			if len(names) < maxNames {
				names = append(names, run.relativeToWorkingDirectory(file))
			}
			if project == nil || !project.roots[run.resolvedKey(file)] {
				standalone = append(standalone, file)
				continue
			}
			if len(project.inputs) == 0 {
				projects = append(projects, project)
			}
			project.inputs = append(project.inputs, file)
		}
	}
	for _, project := range projects {
		run.scan(project.inputs, project.parsed.Options, func(string) bool { return true }, project.config)
	}
	if count > 0 {
		run.note(system.TerminalSafe(fmt.Sprintf("Note: Checking %d additional source file(s) outside the initial projects (%s).", count, escapeLineBreaks(strings.Join(names, ", ")))))
	}
	return standalone
}
