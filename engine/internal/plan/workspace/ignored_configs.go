package workspace

import (
	"os"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

// noteIgnoredPackageConfigs names, in one note, the config files of a monorepo's packages: a scan loads one config
// for the whole project, so these have no effect.
func (p *planner) noteIgnoredPackageConfigs(directory string) {
	if len(p.options.Files) > 0 {
		return
	}
	notes := p.notes
	// Discovery already noted what it had to say about the packages.
	p.notes = nil
	var ignored []string
	// A search that fails has been reported by the plan itself.
	caught(func() { ignored = p.ignoredPackageConfigs(directory) })
	p.notes = notes
	if len(ignored) == 0 {
		return
	}
	p.note(terminalSafe("Note: A scan reads one Loadwise config for the whole project, so these package configs are ignored: " +
		strings.Join(ignored, ", ") + ". Move their settings into the root config, or scan a package folder on its own."))
}

// ignoredPackageConfigs are the package configs, relative to directory, other than the config the scan loads.
func (p *planner) ignoredPackageConfigs(directory string) []string {
	if !p.fs.isDirectory(directory) {
		return nil
	}
	used := p.projectConfigFile(directory)
	if explicit := p.options.Flags.LoadwiseConfig; explicit != "" {
		used = resolveFrom(p.cwd, explicit)
	}
	list := p.discoverWorkspaces(directory, p.options.Workspaces)
	folders := []string{}
	for _, found := range list.packages {
		folders = append(folders, found.Directory.Directory)
	}
	for _, found := range list.withoutConfig {
		folders = append(folders, found.Directory)
	}
	if len(folders) == 0 {
		for _, group := range p.conventionalProjectGroups(directory) {
			for _, project := range group.projects {
				folders = append(folders, project.Directory.Directory)
			}
		}
	}
	ignored := []string{}
	for _, folder := range folders {
		config := p.projectConfigFile(folder)
		if config != "" && fileKey(folder) != fileKey(directory) && fileKey(config) != fileKey(used) {
			ignored = append(ignored, relativePosix(directory, config))
		}
	}
	if len(ignored) == 0 {
		return ignored
	}
	extended := p.extendedConfigs(directory)
	ignored = slices.DeleteFunc(ignored, func(config string) bool { return extended[fileKey(joinPath(directory, config))] })
	slices.Sort(ignored)
	return slices.Compact(ignored)
}

// extendedConfigs are the files the scan's config extends, by file key: their settings do apply.
func (p *planner) extendedConfigs(directory string) map[string]bool {
	var explicit *string
	if flag := p.options.Flags.LoadwiseConfig; flag != "" {
		explicit = &flag
	}
	// A config that does not load has been reported by then. The files read before the failure are still listed.
	files, _, _ := lwconfig.ConfigDependencies(directory, explicit, p.cwd, os.Getenv)
	extended := map[string]bool{}
	for _, file := range files {
		extended[fileKey(file)] = true
	}
	return extended
}
