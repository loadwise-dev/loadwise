package workspace

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// Ownership is WorkspaceSourceOwnership of source-inputs.ts: the root jsconfig keeps the files of promoted package
// configs out of its own scan. Keys are file keys.
type Ownership struct {
	RootConfig     string
	RootExclusions map[string]bool
	PromotedScopes map[string]string
	buildEntries   map[string]ScanEntry
}

// Workspace is WorkspaceTarget of cli-types.ts: the packages of a monorepo, or the projects inferred under a folder
// without a config, that one source check covers.
type Workspace struct {
	Directory string
	ReadOnly  bool
	// Configs are config files, or folders whose own config reports only the files inside them.
	Configs         []string
	Ownership       *Ownership
	SkippedSources  []string
	StandaloneFiles []string
	// OmittedProjects lists inferred project folders beyond the discovery limit, relative to Directory.
	OmittedProjects []string
	// StandaloneScope is nil when the target sets none.
	StandaloneScope []string
	// Packages name each package and its folder relative to the working directory.
	Packages []Directory
	// scriptsLeftOut marks in-scope sources left unchecked for lack of a config.
	// componentsLeftOut indicates that some of those are JSX files.
	scriptsLeftOut, componentsLeftOut bool
}

type selection struct {
	Directory
	config         string
	sources        []string
	skippedSources []string
	container      bool
}

func (s selection) hasConfig() bool { return s.config != "" }

type rootCoverage struct {
	jsconfigSources  map[string]bool
	leavesOut        func(workspace Directory) bool
	sweepsJavaScript func(file string) bool
}

// rootCoverage: a root config with project references names its packages itself, so it leaves none out.
func (p *planner) rootCoverage(directory string) rootCoverage {
	sources := []string{}
	configs := []string{}
	allowsJavaScript := false
	for _, name := range projectConfigNames {
		config := joinPath(directory, name)
		if !p.fs.exists(config) {
			continue
		}
		parsed := p.configs.readSourceList(config)
		if parsed == nil || len(parsed.references) > 0 {
			return rootCoverage{
				leavesOut:        func(Directory) bool { return false },
				sweepsJavaScript: func(string) bool { return false },
			}
		}
		for _, file := range parsed.fileNames {
			if isSourceInput(file) {
				sources = append(sources, file)
			}
		}
		configs = append(configs, config)
		if parsed.allowsJs {
			allowsJavaScript = true
		}
	}
	// Every source and folder above one, so that each workspace is one lookup and not a pass over all sources.
	var holdsSources map[string]bool
	coverage := rootCoverage{
		leavesOut: func(workspace Directory) bool {
			if holdsSources == nil {
				for _, config := range configs {
					sources = append(sources, p.configs.componentRoots(config)...)
				}
				holdsSources = foldersHolding(sources)
			}
			return !holdsSources[fileKey(filepath.Clean(workspace.Directory))]
		},
	}
	if len(configs) == 1 && filepath.Base(configs[0]) == "jsconfig.json" {
		coverage.jsconfigSources = map[string]bool{}
		for _, file := range sources {
			coverage.jsconfigSources[fileKey(file)] = true
		}
	}
	var exclusions []func(string) bool
	coverage.sweepsJavaScript = func(file string) bool {
		if allowsJavaScript {
			return false
		}
		if exclusions == nil {
			for _, config := range configs {
				exclusions = append(exclusions, p.configs.excludedBy(config))
			}
		}
		return !slices.ContainsFunc(exclusions, func(isExcluded func(string) bool) bool { return isExcluded(file) })
	}
	return coverage
}

// foldersHolding are the keys of files and of every folder above one of them.
func foldersHolding(files []string) map[string]bool {
	holding := map[string]bool{}
	for _, file := range files {
		for current := fileKey(filepath.Clean(file)); !holding[current]; current = filepath.Dir(current) {
			holding[current] = true
		}
	}
	return holding
}

// listsSources: a left-out package config that lists no sources adds nothing to check.
func (p *planner) listsSources(workspace Package) bool {
	parsed := p.configs.readSourceList(workspace.Config)
	return parsed != nil && (len(parsed.references) > 0 || slices.ContainsFunc(parsed.fileNames, isSourceInput) ||
		len(p.configs.componentRoots(workspace.Config)) > 0)
}

var javaScriptFile = regexp.MustCompile(`(?i)\.[cm]?jsx?$`)

func (p *planner) workspaceOwnedRoots(workspace Package) []string {
	var parsed *parsedConfig
	// Some malformed configs throw during discovery. The root scan still owns their files.
	if caught(func() { parsed = p.configs.readSourceList(workspace.Config) }) {
		return nil
	}
	if parsed == nil || parsed.errors > 0 || len(parsed.references) > 0 {
		return nil
	}
	owned := []string{}
	for _, file := range parsed.fileNames {
		if isSourceInput(file) && insideOrEqual(workspace.Directory.Directory, file) {
			owned = append(owned, fileKey(file))
		}
	}
	return owned
}

type checkedWorkspaces struct {
	workspaceList
	ownership   *Ownership
	keepsSource func(file string) bool
}

// workspacesToCheck is the workspaces to check beside a root config, and which sources of a configless one it does
// not already check; nil is undefined.
func (p *planner) workspacesToCheck(directory string, rootConfig string, discovered workspaceList) *checkedWorkspaces {
	if rootConfig == "" {
		return &checkedWorkspaces{workspaceList: discovered, keepsSource: func(string) bool { return true }}
	}
	if len(discovered.packages) == 0 && len(discovered.withoutConfig) == 0 {
		return nil
	}
	coverage := p.rootCoverage(directory)
	rootExclusions := map[string]bool{}
	promotedScopes := map[string]string{}
	packages := []Package{}
	for _, workspace := range discovered.packages {
		if coverage.leavesOut(workspace.Directory) {
			if p.listsSources(workspace) {
				packages = append(packages, workspace)
			}
			continue
		}
		if coverage.jsconfigSources == nil || filepath.Base(workspace.Config) != "tsconfig.json" {
			continue
		}
		ownedFiles := p.workspaceOwnedRoots(workspace)
		if !slices.ContainsFunc(ownedFiles, func(file string) bool {
			return !javaScriptFile.MatchString(file) && coverage.jsconfigSources[file]
		}) {
			continue
		}
		for _, file := range ownedFiles {
			rootExclusions[file] = true
		}
		promotedScopes[fileKey(workspace.Config)] = workspace.Directory.Directory
		packages = append(packages, workspace)
	}
	withoutConfig := []Directory{}
	for _, workspace := range discovered.withoutConfig {
		if coverage.leavesOut(workspace) {
			withoutConfig = append(withoutConfig, workspace)
		}
	}
	if len(packages) == 0 && len(withoutConfig) == 0 {
		return nil
	}
	result := &checkedWorkspaces{
		workspaceList: workspaceList{packages: packages, withoutConfig: withoutConfig},
		keepsSource: func(file string) bool {
			return !javaScriptFile.MatchString(file) || !coverage.sweepsJavaScript(file)
		},
	}
	if len(promotedScopes) > 0 {
		result.ownership = &Ownership{RootConfig: fileKey(rootConfig), RootExclusions: rootExclusions, PromotedScopes: promotedScopes}
	}
	return result
}

func (p *planner) noteUncheckedWorkspaces(workspaces []selection) {
	for _, workspace := range workspaces {
		explanation := "a sub-folder's own tsconfig.json or jsconfig.json holds some sources; skipped those sources. Add a tsconfig.json to the package to check them."
		if workspace.container {
			explanation = "it contains sources outside the outer workspace scan; skipped those sources. Check the nested workspace separately."
		}
		p.note("Note: workspace " + workspace.Name + " has no tsconfig.json or jsconfig.json, and " + explanation)
	}
}

func (p *planner) noteConfiglessCoverage(directory string, skippedSources []string) {
	if len(skippedSources) == 0 {
		return
	}
	p.note("Note: " + directory + " has no tsconfig.json or jsconfig.json, and a sub-folder's own tsconfig.json or jsconfig.json holds some sources; skipped those sources. Check the nested project separately.")
}

func (p *planner) noteInferredProjects(directory string, scanned []string, omitted []string) {
	p.note(terminalSafe("Note: " + directory + " has no tsconfig.json or jsconfig.json; scanned " + strconv.Itoa(len(scanned)) +
		" nested project(s) with their own config: " + strings.Join(scanned, ", ") + "."))
	if len(omitted) == 0 {
		return
	}
	p.note(terminalSafe("Note: found " + strconv.Itoa(len(scanned)+len(omitted)) + " nested projects in " + directory +
		" and checked at most " + strconv.Itoa(maximumNestedProjects) + "; skipped " + strings.Join(omitted, ", ") +
		". Check those projects separately with -p <folder>."))
}

func sweepExclusions(unchecked []selection, rootSkipped []string) []string {
	exclusions := []string{}
	for _, workspace := range unchecked {
		exclusions = append(exclusions, workspace.skippedSources...)
	}
	return append(exclusions, rootSkipped...)
}

func (p *planner) relativeToCwd(target string) string {
	if relative := relativePosix(p.cwd, target); relative != "" {
		return relative
	}
	return "."
}

func (p *planner) conventionalTarget(directory string, rootConfig string) *Workspace {
	options := p.options
	if rootConfig != "" || options.Fix || options.Policy != "" || options.Flags.LoadwiseConfig != "" {
		return nil
	}
	inferred := p.inferredProjects(directory, nil)
	if len(inferred.projects) == 0 && len(inferred.standalone) == 0 {
		return nil
	}
	projectFolders := []string{}
	for _, project := range inferred.projects {
		projectFolders = append(projectFolders, relativePosix(directory, project.Directory.Directory))
	}
	coverage := p.configlessCoverage(directory, func(root string, exclude []string) []string {
		return p.listFiles(root, append(slices.Clone(exclude), projectFolders...))
	})
	skippedSources := []string{}
	standaloneFiles := inferred.standalone
	if coverage != nil {
		skippedSources, standaloneFiles = coverage.skippedSources, coverage.sources
	}
	if len(projectFolders) > 0 {
		p.noteInferredProjects(directory, projectFolders, inferred.omitted)
	}
	loose := p.checkableFiles(directory, inferred.loose, isCheckedSource)
	if len(loose) > 0 {
		p.note(terminalSafe("Note: " + directory + " has no tsconfig.json or jsconfig.json; left out " + scriptCount(loose) +
			", outside its packages and nested projects. Add a tsconfig.json to check them."))
	}
	p.noteConfiglessCoverage(directory, skippedSources)
	target := &Workspace{
		Directory:       directory,
		ReadOnly:        true,
		Configs:         []string{},
		StandaloneFiles: standaloneFiles,
		OmittedProjects: inferred.omitted,
		SkippedSources:  skippedSources,
		StandaloneScope: []string{},
		Packages:        []Directory{},

		scriptsLeftOut:    len(loose) > 0,
		componentsLeftOut: slices.ContainsFunc(loose, frontendJSX.MatchString),
	}
	for _, project := range inferred.projects {
		target.Configs = append(target.Configs, project.Directory.Directory)
		target.StandaloneScope = append(target.StandaloneScope, project.Directory.Directory)
		target.Packages = append(target.Packages, Directory{project.Name, p.relativeToCwd(project.Directory.Directory)})
	}
	return target
}

// workspaceTarget: a directory without its own config, or an explicit --workspace, means a monorepo; nil is a
// single-project scan.
func (p *planner) workspaceTarget() *Workspace {
	options := p.options
	directory := resolveFrom(p.cwd, options.Project)
	isDirectory := p.fs.isDirectory(directory)
	if len(options.Files) > 0 || !isDirectory {
		if len(options.Workspaces) > 0 {
			throw("--workspace needs a monorepo directory.")
		}
		return nil
	}
	rootConfig := ""
	if len(options.Workspaces) == 0 {
		rootConfig = p.projectConfig(directory, nil)
	}
	discovered := p.discoverWorkspaces(directory, options.Workspaces)
	p.workspaceBoundaries = discovered.boundaries
	toCheck := p.workspacesToCheck(directory, rootConfig, discovered)
	if toCheck == nil {
		return nil
	}
	selectedDirectories := []string{}
	for _, workspace := range discovered.packages {
		selectedDirectories = append(selectedDirectories, workspace.Directory.Directory)
	}
	for _, workspace := range discovered.withoutConfig {
		selectedDirectories = append(selectedDirectories, workspace.Directory)
	}
	selected := []selection{}
	for _, workspace := range toCheck.packages {
		selected = append(selected, selection{Directory: workspace.Directory, config: workspace.Config})
	}
	var configSkips []string
	for _, workspace := range toCheck.withoutConfig {
		coverage := p.workspacePackageCoverage(workspace.Directory, selectedDirectories, p.listFiles)
		if len(coverage.buildEntries) > 0 {
			if toCheck.ownership == nil {
				toCheck.ownership = &Ownership{}
			}
			toCheck.ownership.addBuildEntries(coverage.buildEntries)
		}
		configSkips = append(configSkips, coverage.configSkips...)
		sources := slices.DeleteFunc(slices.Clone(coverage.sources), func(file string) bool { return !toCheck.keepsSource(file) })
		selected = append(selected, selection{
			Directory:      workspace,
			sources:        sources,
			skippedSources: coverage.skippedSources,
			container:      coverage.container,
		})
		for _, config := range coverage.configs {
			folder := filepath.Dir(config)
			selected = append(selected, selection{
				Directory: Directory{workspace.Name + "/" + relativePosix(workspace.Directory, folder), folder},
				config:    config,
			})
		}
	}
	unchecked := []selection{}
	chosen := []selection{}
	for _, workspace := range selected {
		if !workspace.hasConfig() && len(workspace.skippedSources) > 0 {
			unchecked = append(unchecked, workspace)
		}
		if workspace.hasConfig() || len(workspace.sources) > 0 {
			chosen = append(chosen, workspace)
		}
	}
	// A root config the scan falls back to keeps its single-project notes.
	if rootConfig == "" || len(chosen) > 0 {
		if options.Fix && len(unchecked) > 0 {
			names := []string{}
			for _, workspace := range unchecked {
				names = append(names, workspace.Name)
			}
			throw("Workspace packages are missing a source config: " + strings.Join(names, ", ") + ". No fixes applied.")
		}
		p.noteUncheckedWorkspaces(unchecked)
	}
	if len(chosen) == 0 {
		if len(options.Workspaces) > 0 {
			throw("--workspace found no workspace package with JavaScript or TypeScript.")
		}
		return p.conventionalTarget(directory, rootConfig)
	}
	if rootConfig != "" {
		chosen = slices.Insert(chosen, 0, selection{Directory: Directory{".", directory}, config: directory})
	}
	var root *rootSources
	if len(options.Workspaces) == 0 && rootConfig == "" {
		root = p.workspaceRootSources(directory, p.listFiles)
	}
	if root != nil {
		if options.Fix && len(root.skippedSources) > 0 {
			throw(missingNestedConfigError(directory))
		}
		p.noteConfiglessCoverage(directory, root.skippedSources)
		if len(root.sources) > 0 {
			chosen = slices.Insert(chosen, 0, selection{Directory: root.Directory, sources: root.sources, skippedSources: root.skippedSources})
		}
	}
	target := &Workspace{
		Directory:       directory,
		Configs:         []string{},
		Ownership:       toCheck.ownership,
		SkippedSources:  []string{},
		StandaloneFiles: []string{},
		Packages:        []Directory{},
	}
	if rootConfig == "" {
		var rootSkipped []string
		if root != nil {
			rootSkipped = root.skippedSources
		}
		target.SkippedSources = sweepExclusions(unchecked, rootSkipped)
		configSkips = append(configSkips, rootSkipped...)
		for index, file := range configSkips {
			configSkips[index] = relativePosix(directory, file)
		}
		omitted := p.checkableScripts(directory, configSkips)
		target.scriptsLeftOut = len(omitted) > 0
		target.componentsLeftOut = slices.ContainsFunc(omitted, frontendJSX.MatchString)
	}
	for _, workspace := range chosen {
		if workspace.hasConfig() {
			target.Configs = append(target.Configs, workspace.config)
		} else {
			target.StandaloneFiles = append(target.StandaloneFiles, workspace.sources...)
		}
		target.Packages = append(target.Packages, Directory{workspace.Name, p.relativeToCwd(workspace.Directory.Directory)})
	}
	return target
}

func missingNestedConfigError(directory string) string {
	return "No tsconfig.json or jsconfig.json in " + directory + " covers the sources under nested project configs. Run loadwise fix from the project folder, or add a tsconfig.json or jsconfig.json there. No fixes applied."
}
