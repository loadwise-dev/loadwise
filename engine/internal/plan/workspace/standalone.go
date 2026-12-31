package workspace

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	planfiles "github.com/loadwise-dev/loadwise/engine/internal/plan/files"
)

// PartitionMarkup splits the named files for one checker: those the markup scan reads and the others, which the source
// scan reads.
func PartitionMarkup(command string, named []string) (sources, markup []string) {
	accepts := map[string]func(string) bool{"a11y": isMarkupFile, "perf": isPerfMarkupFile}[command]
	for _, file := range named {
		if accepts != nil && accepts(file) {
			markup = append(markup, file)
		} else {
			sources = append(sources, file)
		}
	}
	return sources, markup
}

// DiscoverStandalone plans the run of `loadwise perf`, `rel`, `sec` or `a11y`: the files named on the command line
// are options.Files, of which markup are those the markup scan reads.
func DiscoverStandalone(cwd string, options Options, command string, markup []string) (*Source, error) {
	p := newPlanner(cwd, options)
	source := &Source{Commands: []string{command}, Project: options.Project, Notes: []string{}}
	p.notes = &source.Notes
	err := run(func() {
		p.planSource(source)
		p.noteIgnoredPackageConfigs(resolveFrom(p.cwd, options.Project))
		if len(options.Files) == 0 {
			return
		}
		source.NamedFiles = slices.DeleteFunc(slices.Clone(options.Files), func(file string) bool {
			return slices.Contains(markup, file)
		})
		source.SkipProgram = len(source.NamedFiles) == 0
		switch {
		case len(markup) == 0:
		case command == "perf":
			source.Markup = p.namedMarkup("perf", markup)
		case command == "a11y":
			source.AccessibilityMarkup = p.namedMarkup("a11y", markup)
		}
	})
	return source, err
}

// namedMarkup is the payload of a markup scan of the files named on the command line, which reads them whether or
// not the config ignores them.
func (p *planner) namedMarkup(mode string, named []string) *MarkupPayload {
	payload := &MarkupPayload{Mode: mode, Explicit: true, Files: []string{}, AstroSources: map[string]string{}, AstroErrors: map[string]string{}}
	seen := map[string]bool{}
	for _, name := range named {
		absolute := resolveFrom(p.cwd, name)
		file := filepath.ToSlash(absolute)
		if seen[file] {
			continue
		}
		seen[file] = true
		payload.Files = append(payload.Files, file)
		if strings.ToLower(nodeExtension(file)) != ".astro" {
			continue
		}
		if text, err := observed.ReadFile(absolute); err != nil {
			payload.AstroErrors[file] = err.Error()
		} else {
			payload.AstroSources[file] = string(text)
		}
	}
	return payload
}

// SourceSettingsDirectory is sourceSettingsDirectory of workspaces.ts: the folder whose settings a scan of project
// reads, known without discovering what it scans.
func SourceSettingsDirectory(cwd, project string) (directory string, err error) {
	p := newPlanner(cwd, Options{Directories: planfiles.NewWorkingTree().Directories()})
	err = run(func() {
		input := resolveFrom(p.cwd, project)
		if p.fs.isFile(input) {
			directory = filepath.Dir(input)
			return
		}
		config := p.projectConfig(input, nil)
		if config == "" {
			config = p.coveringConfig(input)
		}
		if config == "" {
			directory = input
			return
		}
		directory = filepath.Dir(config)
	})
	return directory, err
}

// HasWorkspaceDeclaration is hasWorkspaceDeclaration of workspace-manifest.ts; an unreadable manifest counts.
func HasWorkspaceDeclaration(root string) (declared bool) {
	p := newPlanner(root, Options{Directories: planfiles.NewWorkingTree().Directories()})
	if err := run(func() { declared = p.fs.hasWorkspaceDeclaration(root) }); err != nil {
		return true
	}
	return declared
}
