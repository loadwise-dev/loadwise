package workspace

import (
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// Recognize one literal option in a single command. Shell substitutions,
// command chains and paths needing expansion are not project declarations.
var buildConfigOption = regexp.MustCompile(
	`^[ \t]*[\w./@+-]+(?:[ \t]+[\w./@=+-]+)*[ \t]+--tsconfig(?:=|[ \t]+)` +
		`([\w./@+-]+|"[\w ./@+-]+"|'[\w ./@+-]+')(?:[ \t]+[\w./@=+-]+)*[ \t]*$`)

func buildConfigPaths(manifest map[string]any) map[string]bool {
	scripts, _ := manifest["scripts"].(map[string]any)
	paths := make(map[string]bool)
	for name, script := range scripts {
		if name != "build" && !strings.HasPrefix(name, "build:") {
			continue
		}
		command, _ := script.(string)
		if strings.Count(command, "--tsconfig") != 1 || strings.Contains(command, " -- ") {
			continue
		}
		if match := buildConfigOption.FindStringSubmatch(command); match != nil {
			path := strings.TrimPrefix(strings.Trim(match[1], "'\""), "./")
			if fs.ValidPath(path) {
				paths[path] = true
			}
		}
	}
	return paths
}

// Match against config owners already discovered inside this package. Never
// use a script argument as a filesystem path or to discover another project.
func (p *planner) nestedBuildConfigs(directory string, owners, covered []string) []string {
	if len(owners) == 0 {
		return nil
	}
	paths := buildConfigPaths(p.fs.readJSON(joinPath(directory, "package.json")))
	if len(paths) == 0 {
		return nil
	}
	var configs []string
	for _, folder := range owners {
		relative := relativePosix(directory, folder) + "/tsconfig.json"
		if !paths[relative] || slices.Contains(covered, folder) {
			continue
		}
		delete(paths, relative)
		if config := p.projectConfig(folder, nil); filepath.Base(config) == "tsconfig.json" {
			configs = append(configs, config)
		}
	}
	slices.Sort(configs)
	return configs
}

type nestedSource struct {
	file, owner string
}

// A parent build can include a child project for types. Report only roots
// belonging to this config, keeping unlisted files in the coverage gap.
func buildEntry(config string, listed []string, roots map[string]nestedSource, built map[string]bool) ScanEntry {
	entry := ScanEntry{Config: config, Scope: filepath.Dir(config), Explicit: true, ExcludedRoots: make(map[string]bool)}
	for _, file := range listed {
		key := fileKey(file)
		source, known := roots[key]
		if !known || source.owner != entry.Scope {
			entry.ExcludedRoots[key] = true
			continue
		}
		built[source.file] = true
	}
	return entry
}

func (p *planner) addNestedBuilds(result *nestedCoverage, configs, files, owners []string) map[string]bool {
	if len(configs) == 0 {
		return nil
	}
	roots := make(map[string]nestedSource, len(files))
	for index, file := range files {
		roots[fileKey(filepath.ToSlash(file))] = nestedSource{file, owners[index]}
	}
	built := make(map[string]bool)
	result.buildEntries = make(map[string]ScanEntry)
	for _, config := range configs {
		parsed := p.configs.readSourceList(config)
		// Reference traversal can leave the set of projects named by the package.
		if parsed == nil || parsed.broken || len(parsed.references) != 0 {
			continue
		}
		before := len(built)
		entry := buildEntry(config, parsed.fileNames, roots, built)
		if len(built) == before {
			continue
		}
		result.configs = append(result.configs, config)
		result.buildEntries[fileKey(config)] = entry
	}
	return built
}

func (ownership *Ownership) addBuildEntries(entries map[string]ScanEntry) {
	if ownership.buildEntries == nil {
		ownership.buildEntries = make(map[string]ScanEntry)
	}
	maps.Copy(ownership.buildEntries, entries)
}
