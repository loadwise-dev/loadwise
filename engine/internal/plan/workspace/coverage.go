package workspace

import (
	"path/filepath"
	"slices"
	"strconv"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
)

var (
	implementationSource = regexp.MustCompile(`(?i)\.[cm]?[jt]sx?$`)
	declarationFile      = regexp.MustCompile(`(?i)\.d\.[cm]?ts$`)
)

// isCheckedSource includes components whose script blocks are checked like source files.
func isCheckedSource(file string) bool {
	return isSourceInput(file) || componentFile.MatchString(file)
}

// isSourceInput leaves out `.d.ts`, `.d.mts` and `.d.cts` files; names such as `types.d.js` and `types.d.tsx` count.
func isSourceInput(file string) bool {
	return implementationSource.MatchString(file) && !declarationFile.MatchString(file)
}

// nestedConfigLookup finds the nearest sub-folder of the package that holds a source with its own tsconfig.json or
// jsconfig.json; siblings share the same answer.
func (p *planner) nestedConfigLookup(directory string) func(file string) string {
	packageRoot := resolveFrom(p.cwd, directory)
	owners := map[string]string{}
	var owner func(folder string) string
	owner = func(folder string) string {
		if folder == packageRoot || folder == filepath.Dir(folder) {
			return ""
		}
		if known, ok := owners[folder]; ok {
			return known
		}
		result := folder
		if p.projectConfig(folder, nil) == "" {
			result = owner(filepath.Dir(folder))
		}
		owners[folder] = result
		return result
	}
	return func(file string) string { return owner(filepath.Dir(resolveFrom(packageRoot, file))) }
}

// hasOwnEntry: only Node's own entry fields count, since `module` and `browser` are bundler hints.
func hasOwnEntry(manifest map[string]any) bool {
	return hasField(manifest, "main") || hasField(manifest, "exports") || hasField(manifest, "bin")
}

// inventory is WorkspaceFileInventory: the relative POSIX paths under a folder, minus the excluded sub-folders.
type inventory func(directory string, exclude []string) []string

type looseCoverage struct {
	sources        []string
	skippedSources []string
	children       []string
	nestedConfig   func(file string) string
}

// hasSourceManifest: a Deno manifest also marks a source root. Use the ordinary inventory
// (including member folders), without interpreting it as a tsconfig.
func (p *planner) hasSourceManifest(directory string) bool {
	return p.fs.isFile(joinPath(directory, "package.json")) || p.fs.lstatIsFile(joinPath(directory, "deno.json")) ||
		p.fs.lstatIsFile(joinPath(directory, "deno.jsonc"))
}

// configlessCoverage infers the sources of a package without its own TypeScript project.
func (p *planner) configlessCoverage(directory string, list inventory) *looseCoverage {
	if list == nil {
		list = p.listFiles
	}
	manifestFile := joinPath(directory, "package.json")
	if !p.hasSourceManifest(directory) || p.projectConfig(directory, nil) != "" {
		return nil
	}
	patterns := p.workspacePatterns(directory, nil)
	if len(patterns) > 0 && !hasOwnEntry(p.fs.readJSON(manifestFile)) {
		return nil
	}
	children := p.packageDirectories(directory, patterns, "", nil)
	packageFolders := make([]string, 0, len(children))
	for _, folder := range children {
		packageFolders = append(packageFolders, relativePosix(directory, folder))
	}
	nestedConfig := p.nestedConfigLookup(directory)
	coverage := &looseCoverage{
		sources:        []string{},
		skippedSources: []string{},
		children:       children,
		nestedConfig:   nestedConfig,
	}
	for _, file := range list(directory, packageFolders) {
		if !isCheckedSource(file) {
			continue
		}
		absolute := resolveFrom(p.cwd, directory, file)
		if nestedConfig(file) != "" {
			coverage.skippedSources = append(coverage.skippedSources, absolute)
		} else {
			coverage.sources = append(coverage.sources, absolute)
		}
	}
	return coverage
}

// noteUnconfiguredSources is noteUnconfiguredSources of security/cli.ts: without a manifest no source is inferred.
func (p *planner) noteUnconfiguredSources(directory string) {
	if p.fs.isFile(joinPath(directory, "package.json")) ||
		!slices.ContainsFunc(p.listFiles(directory, nil), implementationSource.MatchString) {
		return
	}
	p.note("Note: " + directory + " has no tsconfig.json, jsconfig.json or package.json, so its JavaScript and TypeScript sources were not checked. Pass source files explicitly or add a tsconfig.json.")
}

func (p *planner) configlessSources(directory string) []string {
	if coverage := p.configlessCoverage(directory, nil); coverage != nil && len(coverage.sources) > 0 {
		return coverage.sources
	}
	return nil
}

type rootSources struct {
	Directory
	looseCoverage
}

// workspaceRootSources is a workspace root that publishes code of its own, checked beside its packages.
func (p *planner) workspaceRootSources(root string, list inventory) *rootSources {
	if len(p.workspacePatterns(root, nil)) == 0 {
		return nil
	}
	coverage := p.configlessCoverage(root, list)
	if coverage == nil {
		return nil
	}
	name, isString := p.fs.readJSON(joinPath(root, "package.json"))["name"].(string)
	if !isString {
		name = "."
	}
	return &rootSources{Directory{name, root}, *coverage}
}

// hasWorkspaceSources is whether a monorepo root has a package the source checkers can read.
func (p *planner) hasWorkspaceSources(root string) bool {
	list := p.discoverWorkspaces(root, nil)
	if len(list.packages) > 0 {
		return true
	}
	for _, workspace := range list.withoutConfig {
		if p.hasConfiglessProjects(workspace.Directory) {
			return true
		}
	}
	return false
}

func (p *planner) hasConfiglessProjects(directory string) bool {
	coverage := p.configlessCoverage(directory, nil)
	if coverage == nil {
		return false
	}
	return len(coverage.sources) > 0 || len(p.nestedProjectCoverage(directory, coverage.skippedSources, coverage.nestedConfig).configs) > 0
}

const noSourcesDetail = ", which has no JavaScript or TypeScript sources"

// missingSourcesDetail is the clause after "no tsconfig.json or jsconfig.json in <folder>".
func (p *planner) missingSourcesDetail(directory string) string {
	if !p.fs.isFile(joinPath(directory, "package.json")) {
		listing, err := p.lister.List(ListRequest{Dir: directory, CollectSkipped: true})
		if err != nil || mayHoldSources(listing) {
			return ""
		}
		return noSourcesDetail
	}
	if len(p.workspacePatterns(directory, nil)) > 0 {
		return p.missingWorkspaceSourcesDetail(directory)
	}
	if slices.ContainsFunc(p.listFiles(directory, nil), isSourceInput) {
		return ", whose sources sit under sub-folders with their own tsconfig.json or jsconfig.json"
	}
	return noSourcesDetail
}

// mayHoldSources is false only for a folder that was read in full and has no source.
func mayHoldSources(listing Listing) bool {
	return len(listing.SkippedFiles) > 0 || slices.ContainsFunc(listing.Files, isSourceInput)
}

// noteUncheckedComponents says which scripts an accessibility check could not read in a folder without a manifest to
// infer them from, when a plain script among them is a component, and whether it did. Nothing about a .js name tells
// that it holds one.
func (p *planner) noteUncheckedComponents(directory string) bool {
	scripts := p.checkableScripts(directory, p.listFiles(directory, nil))
	if !p.holdsComponentScripts(directory, scripts) {
		return false
	}
	p.note(terminalSafe("Note: no tsconfig.json, jsconfig.json or package.json in " + directory +
		"; the accessibility checker left out " + scriptCount(scripts) + ". Add a tsconfig.json to check them."))
	return true
}

// noteMarkupOnly says which scripts a performance check that read only markup left out, and whether there are any.
func (p *planner) noteMarkupOnly(directory string) bool {
	scripts := p.checkableScripts(directory, p.listFiles(directory, nil))
	if len(scripts) == 0 {
		return false
	}
	p.note(terminalSafe("Note: no tsconfig.json or jsconfig.json in " + directory + "; the performance checker read only its markup and left out " +
		scriptCount(scripts) + ". Add a tsconfig.json to check them."))
	return true
}

// checkableScripts are the files a scan with a config would check: not generated, minified, ignored by the settings,
// unchanged in a changed-lines check or the configuration of a tool.
func (p *planner) checkableScripts(directory string, files []string) []string {
	return p.checkableFiles(directory, files, isSourceInput)
}

func (p *planner) checkableFiles(directory string, files []string, isSource func(string) bool) []string {
	scripts := []string{}
	realDirectory := directory
	if p.options.IsChanged != nil {
		realDirectory = p.fs.realTarget(directory, 0)
	}
	for _, file := range files {
		if isSource(file) && !isGeneratedPath(file, false) && !sharedmisc.IsVendoredMinified(file) &&
			!perfanalysis.IsJavaScriptToolConfig(file) &&
			(p.options.IsScanned == nil || p.options.IsScanned(resolveFrom(directory, file))) &&
			(p.options.IsIgnored == nil || !p.options.IsIgnored(resolveFrom(directory, file))) &&
			(p.options.IsChanged == nil || p.options.IsChanged(resolveFrom(realDirectory, file))) {
			scripts = append(scripts, file)
		}
	}
	return scripts
}

func scriptCount(scripts []string) string {
	return strconv.Itoa(len(scripts)) + " JavaScript or TypeScript file(s), such as " + scripts[0]
}

func (p *planner) missingWorkspaceSourcesDetail(root string) string {
	hasSkippedSources := func(directory string) bool {
		coverage := p.configlessCoverage(directory, nil)
		return coverage != nil && len(coverage.skippedSources) > 0
	}
	const nested = "sit under sub-folders with their own tsconfig.json or jsconfig.json"
	rootDetail := "a workspace root without a main, exports or bin entry of its own"
	if hasOwnEntry(p.fs.readJSON(joinPath(root, "package.json"))) {
		if hasSkippedSources(root) {
			rootDetail = "a workspace root whose own sources " + nested
		} else {
			rootDetail = "a workspace root with no sources to check outside its workspace packages"
		}
	}
	packageDetail := "no workspace package has sources to check"
	for _, workspace := range p.discoverWorkspaces(root, nil).withoutConfig {
		if hasSkippedSources(workspace.Directory) {
			packageDetail = "workspace package sources " + nested
			break
		}
	}
	return ", " + rootDetail + ", and " + packageDetail
}

type packageCoverage struct {
	container      bool
	sources        []string
	skippedSources []string
	configSkips    []string // Excludes nested workspaces outside the selected scope.
	configs        []string
	buildEntries   map[string]ScanEntry
}

// workspacePackageCoverage is which files a selected package leaves to nested workspaces, accounting for children
// the outer workspace selects independently.
func (p *planner) workspacePackageCoverage(directory string, selectedDirectories []string, list inventory) packageCoverage {
	coverage := p.configlessCoverage(directory, list)
	var children []string
	var lookup func(file string) string
	if coverage != nil {
		children = coverage.children
		lookup = coverage.nestedConfig
	} else {
		children = p.packageDirectories(directory, p.workspacePatterns(directory, nil), "", nil)
	}
	selectedChildren := []string{}
	for _, child := range selectedDirectories {
		if child != directory && insideOrEqual(directory, child) {
			selectedChildren = append(selectedChildren, child)
		}
	}
	outsideSelectedChildren := func(file string) bool {
		return !slices.ContainsFunc(selectedChildren, func(child string) bool { return insideOrEqual(child, file) })
	}
	nestedWorkspaceSkips := []string{}
	if coverage == nil || len(children) > 0 {
		for _, file := range list(directory, nil) {
			if !isSourceInput(file) {
				continue
			}
			absolute := resolveFrom(p.cwd, directory, file)
			underChild := slices.ContainsFunc(children, func(child string) bool { return insideOrEqual(child, absolute) })
			if outsideSelectedChildren(absolute) && (coverage == nil || underChild) {
				nestedWorkspaceSkips = append(nestedWorkspaceSkips, absolute)
			}
		}
	}
	var sources, skipped []string
	if coverage != nil {
		sources = slices.DeleteFunc(slices.Clone(coverage.sources), func(file string) bool { return !outsideSelectedChildren(file) })
		skipped = slices.DeleteFunc(slices.Clone(coverage.skippedSources), func(file string) bool { return !outsideSelectedChildren(file) })
	}
	nested := p.nestedProjectCoverage(directory, skipped, lookup)
	return packageCoverage{
		container:      len(nestedWorkspaceSkips) > 0,
		sources:        append([]string{}, sources...),
		skippedSources: append(slices.Clone(nested.skippedSources), nestedWorkspaceSkips...),
		configSkips:    nested.skippedSources,
		configs:        nested.configs,
		buildEntries:   nested.buildEntries,
	}
}

var nestedProjectFolders = []string{"admin", "server"}

type nestedCoverage struct {
	configs        []string
	skippedSources []string
	buildEntries   map[string]ScanEntry
}

// Packages without a config can use conventional admin/server projects or name
// their own projects in build scripts. Only files' nearest configs are candidates.
func (p *planner) nestedProjectCoverage(directory string, skippedSources []string, lookup func(file string) string) nestedCoverage {
	if lookup == nil {
		lookup = p.nestedConfigLookup(directory)
	}
	owners := make([]string, len(skippedSources))
	for index, file := range skippedSources {
		owners[index] = lookup(file)
	}
	covered := []string{}
	for _, folder := range nestedProjectFolders {
		resolved := resolveFrom(p.cwd, directory, folder)
		if slices.Contains(owners, resolved) {
			covered = append(covered, resolved)
		}
	}
	result := nestedCoverage{configs: []string{}, skippedSources: []string{}}
	for _, folder := range covered {
		if config := p.projectConfig(folder, nil); config != "" {
			result.configs = append(result.configs, config)
		}
	}
	buildConfigs := p.nestedBuildConfigs(directory, owners, covered)
	built := p.addNestedBuilds(&result, buildConfigs, skippedSources, owners)
	for index, file := range skippedSources {
		if !slices.Contains(covered, owners[index]) && !built[file] {
			result.skippedSources = append(result.skippedSources, file)
		}
	}
	return result
}

func (p *planner) isPackageRoot(directory string) bool {
	return p.fs.isFile(joinPath(directory, "package.json")) || p.fs.exists(joinPath(directory, ".git"))
}

// coveringConfig is the nearest ancestor config whose program includes files under the folder, searching no higher
// than the package or repository root.
func (p *planner) coveringConfig(directory string) string {
	directory = resolveFrom(p.cwd, directory)
	current := directory
	for !p.isPackageRoot(current) {
		parent := filepath.Dir(current)
		if parent == current {
			return ""
		}
		current = parent
		for _, name := range projectConfigNames {
			candidate := joinPath(current, name)
			if p.fs.isFile(candidate) && p.includesSourceUnder(candidate, directory) {
				return candidate
			}
		}
	}
	return ""
}

func (p *planner) includesSourceUnder(config string, directory string) bool {
	parsed := p.configs.readSourceList(config)
	if parsed == nil {
		return false
	}
	for _, file := range parsed.fileNames {
		if isSourceInput(file) && insideOrEqual(directory, file) {
			return true
		}
	}
	return false
}
