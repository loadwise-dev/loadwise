// Port of lib/shared/workspaces.ts.
// Finds the packages of a monorepo and the TypeScript config each one analyses with. Supports npm/yarn
// `workspaces` (array or { packages }), pnpm-workspace.yaml and lerna.json, with the globs of lib/shared/system/glob.ts.
package sharedcore

import (
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/locale"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

type WorkspaceDirectory struct {
	Name      string
	Directory string
}

func (workspace WorkspaceDirectory) workspaceName() string      { return workspace.Name }
func (workspace WorkspaceDirectory) workspaceDirectory() string { return workspace.Directory }

type WorkspacePackage struct {
	WorkspaceDirectory
	Config string
}

// WorkspaceList is the result shape `{ packages, withoutConfig }` of discoverWorkspaces.
type WorkspaceList struct {
	Packages      []WorkspacePackage
	WithoutConfig []WorkspaceDirectory
}

var projectConfigs = []string{"tsconfig.json", "jsconfig.json"}

// workspacePath is `WorkspacePath`; a nil result is TypeScript's undefined.
type workspacePath func(filename string) *string

func declaredPath(filename string) *string { return &filename }

// fileStat is the part of fs.Stats this file reads.
type fileStat struct {
	isFile      bool
	isDirectory bool
}

// statIfPresent is fs.statSync(filename, { throwIfNoEntry: false }). The file system reports no error code, so a path
// it cannot read is absent here, where TypeScript throws for all but a missing entry.
func statIfPresent(fileSystem vfs.FS, filename *string) *fileStat {
	if filename == nil {
		return nil
	}
	isFile, isDirectory := fileSystem.FileExists(*filename), fileSystem.DirectoryExists(*filename)
	if !isFile && !isDirectory {
		return nil
	}
	return &fileStat{isFile: isFile, isDirectory: isDirectory}
}

func isFile(fileSystem vfs.FS, filename *string) bool {
	stat := statIfPresent(fileSystem, filename)
	return stat != nil && stat.isFile
}

func isFileAt(fileSystem vfs.FS, filename string) bool {
	return isFile(fileSystem, &filename)
}

// projectConfig returns ok == false where TypeScript returns undefined. A nil resolvePath is its default,
// declaredPath.
func projectConfig(fileSystem vfs.FS, directory string, resolvePath workspacePath) (string, bool) {
	if resolvePath == nil {
		resolvePath = declaredPath
	}
	for _, name := range projectConfigs {
		candidate := nodeJoin(directory, name)
		if isFile(fileSystem, resolvePath(candidate)) {
			return candidate, true
		}
	}
	return "", false
}

// defaultWorkspacePath is the default of the resolvePath parameters: containedWorkspacePath(workspaceBoundary(root)).
func defaultWorkspacePath(fileSystem vfs.FS, root string) workspacePath {
	return containedWorkspacePath(workspaceBoundary(fileSystem, root))
}

func workspacePatterns(fileSystem vfs.FS, root string, resolvePath workspacePath) []string {
	if resolvePath == nil {
		resolvePath = defaultWorkspacePath(fileSystem, root)
	}
	manifestFile := nodeJoin(root, "package.json")
	manifest := readJson(fileSystem, resolvePath(manifestFile))
	declared, hasDeclared := manifest["workspaces"]
	var fromManifest any
	if _, isArray := declared.([]any); isArray {
		fromManifest = declared
	} else if system.IsRecord(declared) {
		fromManifest = declared.(map[string]any)["packages"]
	}
	if hasDeclared {
		return patternList(fromManifest, "workspaces", manifestFile)
	}
	pnpmFile := nodeJoin(root, "pnpm-workspace.yaml")
	pnpmText := readText(fileSystem, resolvePath(pnpmFile))
	if pnpmText != nil {
		return pnpmPatterns(*pnpmText, pnpmFile)
	}
	lernaFile := nodeJoin(root, "lerna.json")
	lerna := readJson(fileSystem, resolvePath(lernaFile))
	if !hasField(lerna, "packages") {
		return []string{}
	}
	return patternList(lerna["packages"], "packages", lernaFile)
}

// A recursive glob can match an inaccessible directory before it tries to list its children. The file system reports
// no error, so the EACCES/EPERM/ENOTDIR/ENOENT note TypeScript records (noteUnreadable, which stays in Node) has no
// counterpart: an unreadable path is simply absent.
// TODO(F-scan-program): Node cannot receive the "skipped this workspace candidate" coverage note of this function.
func workspaceGlobStat(fileSystem vfs.FS, filename string, resolvePath workspacePath) *fileStat {
	return statIfPresent(fileSystem, resolvePath(filename))
}

func subdirectories(fileSystem vfs.FS, directory *string) []string {
	if directory == nil {
		return []string{}
	}
	names := []string{}
	for _, entry := range system.ReadChildDirectory(fileSystem, *directory, nil) {
		if entry.IsDirectory() && entry.Name != "node_modules" && !strings.HasPrefix(entry.Name, ".") {
			names = append(names, entry.Name)
		}
	}
	return names
}

type segmentSearch struct {
	matches     *jskit.Set[string]
	target      string
	resolvePath workspacePath
	visited     map[string]bool
}

var globMagic = "*?{"

// Directories under `directory` matching the remaining glob segments; `**` spans zero or more
// levels. A membership query visits only directories on the path to its target.
func matchSegments(fileSystem vfs.FS, directory string, segments []string, search *segmentSearch) {
	matches, target, resolvePath, visited := search.matches, search.target, search.resolvePath, search.visited
	if target != "" && !system.IsPathInsideOrEqual(directory, target) {
		return
	}
	// A pattern such as **/*/** can reach the same suffix through several partitions.
	state := strconv.Itoa(len(segments)) + ":" + directory
	if visited[state] {
		return
	}
	visited[state] = true
	if len(segments) == 0 {
		if target == "" || nodeRelative(directory, target) == "" {
			matches.Add(directory)
		}
		return
	}
	segment, rest := segments[0], segments[1:]
	if segment == "**" {
		matchSegments(fileSystem, directory, rest, search)
		if target != "" && nodeRelative(directory, target) == "" {
			return
		}
		for _, name := range subdirectories(fileSystem, resolvePath(directory)) {
			matchSegments(fileSystem, nodeJoin(directory, name), segments, search)
		}
		return
	}
	if !strings.ContainsAny(segment, globMagic) {
		next := nodeJoin(directory, segment)
		if stat := workspaceGlobStat(fileSystem, next, resolvePath); stat != nil && stat.isDirectory {
			matchSegments(fileSystem, next, rest, search)
		}
		return
	}
	matcher := system.GlobExpression(segment)
	for _, name := range subdirectories(fileSystem, resolvePath(directory)) {
		if matcher.Test(name) {
			matchSegments(fileSystem, nodeJoin(directory, name), rest, search)
		}
	}
}

func expandPattern(fileSystem vfs.FS, root string, pattern string, target string, resolvePath workspacePath) *jskit.Set[string] {
	withoutDot := []string{}
	for segment := range strings.SplitSeq(strings.TrimPrefix(system.NormalizeSlashes(pattern), "./"), "/") {
		if segment != "" && segment != "." {
			withoutDot = append(withoutDot, segment)
		}
	}
	segments := []string{}
	for index, segment := range withoutDot {
		if segment != "**" || index == 0 || withoutDot[index-1] != "**" {
			segments = append(segments, segment)
		}
	}
	matches := jskit.NewSet[string]()
	for _, segment := range segments {
		if segment == ".." || strings.Contains(segment, "\x00") {
			return matches
		}
	}
	matchSegments(fileSystem, root, segments, &segmentSearch{matches: matches, target: target, resolvePath: resolvePath, visited: map[string]bool{}})
	return matches
}

func packageDirectories(fileSystem vfs.FS, root string, patterns []string, target string, resolvePath workspacePath) []string {
	if resolvePath == nil {
		resolvePath = defaultWorkspacePath(fileSystem, root)
	}
	included := jskit.NewSet[string]()
	for _, pattern := range patterns {
		exclude := strings.HasPrefix(pattern, "!")
		glob := pattern
		if exclude {
			glob = pattern[1:]
		}
		for _, directory := range expandPattern(fileSystem, root, glob, target, resolvePath).Values() {
			if exclude {
				included.Delete(directory)
			} else {
				included.Add(directory)
			}
		}
	}
	included.Delete(root)
	directories := []string{}
	for _, directory := range included.Values() {
		if stat := workspaceGlobStat(fileSystem, nodeJoin(directory, "package.json"), resolvePath); stat != nil && stat.isFile {
			directories = append(directories, directory)
		}
	}
	jskit.SortStrings(directories)
	return directories
}

// DeclaredWorkspaceDirectories is declaredWorkspaceDirectories; a nil resolvePath is its default.
func DeclaredWorkspaceDirectories(fileSystem vfs.FS, root string, resolvePath workspacePath) []string {
	if resolvePath == nil {
		resolvePath = defaultWorkspacePath(fileSystem, root)
	}
	return packageDirectories(fileSystem, root, workspacePatterns(fileSystem, root, resolvePath), "", resolvePath)
}

// IsWorkspaceMember is isWorkspaceMember.
func IsWorkspaceMember(fileSystem vfs.FS, root string, directory string) bool {
	for _, member := range packageDirectories(fileSystem, root, workspacePatterns(fileSystem, root, nil), directory, nil) {
		if nodeRelative(member, directory) == "" {
			return true
		}
	}
	return false
}

// { packages: [{ name, directory, config }], withoutConfig: [{ name, directory }] } for a monorepo root;
// both lists are empty when the root declares no workspaces.
// The doctor uses canonical paths for filesystem access and keeps declared paths for selectors and display.
func discoverResolvedWorkspaces(fileSystem vfs.FS, root string, resolvePath workspacePath, onUnreadableWorkspace func()) WorkspaceList {
	if resolvePath == nil {
		resolvePath = defaultWorkspacePath(fileSystem, root)
	}
	packages := []WorkspacePackage{}
	withoutConfig := []WorkspaceDirectory{}
	for _, directory := range DeclaredWorkspaceDirectories(fileSystem, root, resolvePath) {
		func() {
			defer func() {
				if thrown := recover(); thrown != nil {
					_, isNotPorted := thrown.(rule.NotPortedError)
					if onUnreadableWorkspace == nil || isNotPorted {
						panic(thrown)
					}
					onUnreadableWorkspace()
				}
			}()
			manifest := resolvePath(nodeJoin(directory, "package.json"))
			if manifest == nil {
				return
			}
			name, isString := readJson(fileSystem, manifest)["name"].(string)
			if !isString {
				name = nodeRelative(root, directory)
			}
			if config, found := projectConfig(fileSystem, directory, resolvePath); found {
				packages = append(packages, WorkspacePackage{WorkspaceDirectory: WorkspaceDirectory{Name: name, Directory: directory}, Config: config})
			} else {
				withoutConfig = append(withoutConfig, WorkspaceDirectory{Name: name, Directory: directory})
			}
		}()
	}
	return WorkspaceList{Packages: packages, WithoutConfig: withoutConfig}
}

func containedWorkspacePath(withinBoundary func(filename string) bool) workspacePath {
	return func(filename string) *string {
		if withinBoundary(filename) {
			return &filename
		}
		return nil
	}
}

// discoverWorkspaces takes the working directory as `caller`, where TypeScript defaults it to process.cwd().
func discoverWorkspaces(fileSystem vfs.FS, root string, selectors []string, caller string) WorkspaceList {
	if len(selectors) == 0 {
		return discoverResolvedWorkspaces(fileSystem, root, nil, nil)
	}
	withinBoundary := workspaceBoundary(fileSystem, root)
	resolvePath := containedWorkspacePath(withinBoundary)
	requirePath := func(filename string) string {
		resolved := resolvePath(filename)
		if resolved == nil {
			throwError(workspaceBoundaryError)
		}
		return *resolved
	}
	requireDeclared := func(filename string) *string {
		resolved := requirePath(filename)
		return &resolved
	}
	directories := packageDirectories(fileSystem, root, workspacePatterns(fileSystem, root, requireDeclared), "", resolvePath)
	readWorkspace := func(directory string) WorkspaceDirectory {
		manifestFile := requirePath(nodeJoin(directory, "package.json"))
		name, isString := readJson(fileSystem, &manifestFile)["name"].(string)
		if !isString {
			name = nodeRelative(root, directory)
		}
		return WorkspaceDirectory{Name: name, Directory: directory}
	}
	workspaces := scopedWorkspaceDirectories(fileSystem, root, selectors, scopedWorkspaceOptions{
		caller:         caller,
		candidates:     directories,
		withinBoundary: withinBoundary,
		readWorkspace:  readWorkspace,
	})
	packages := []WorkspacePackage{}
	withoutConfig := []WorkspaceDirectory{}
	for _, workspace := range workspaces {
		if config, found := projectConfig(fileSystem, workspace.Directory, requireDeclared); found {
			packages = append(packages, WorkspacePackage{WorkspaceDirectory: workspace, Config: config})
		} else {
			withoutConfig = append(withoutConfig, workspace)
		}
	}
	return WorkspaceList{Packages: packages, WithoutConfig: withoutConfig}
}

// projectPathWithin checks the current path. Subsequent filesystem operations are separate from resolution.
func projectPathWithin(fileSystem vfs.FS, root string) workspacePath {
	if !SafeExists(fileSystem, root) {
		throwError("ENOENT: no such file or directory, realpath '" + root + "'")
	}
	resolvedRoot := system.NormalizeSlashes(fileSystem.Realpath(root))
	return func(filename string) *string {
		// ENOENT and ENOTDIR read as undefined.
		if !SafeExists(fileSystem, filename) {
			return nil
		}
		resolved := system.NormalizeSlashes(fileSystem.Realpath(filename))
		if system.IsPathInsideOrEqual(resolvedRoot, resolved) {
			return &resolved
		}
		return nil
	}
}

func isPackageRoot(fileSystem vfs.FS, directory string) bool {
	return isFileAt(fileSystem, nodeJoin(directory, "package.json")) || SafeExists(fileSystem, nodeJoin(directory, ".git"))
}

var (
	sourceFileName      = jsre.MustCompile(`\.[cm]?[jt]sx?$`, "i")
	declarationFileName = jsre.MustCompile(`\.d\.[cm]?ts$`, "i")
)

// configParseHost is the host of getParsedCommandLineOfConfigFile: the program's file system, and a working directory
// that only the (absolute) config path could make a difference to.
type configParseHost struct {
	fileSystem       vfs.FS
	currentDirectory string
}

func (host configParseHost) FS() vfs.FS                  { return host.fileSystem }
func (host configParseHost) GetCurrentDirectory() string { return host.currentDirectory }

func includesSourceUnder(fileSystem vfs.FS, config string, directory string) bool {
	// An uninstalled base config still leaves the include list readable.
	parsed, _ := tsoptions.GetParsedCommandLineOfConfigFile(
		config,
		&core.CompilerOptions{},
		nil,
		configParseHost{fileSystem: fileSystem, currentDirectory: nodeDirname(config)},
		nil,
	)
	if parsed == nil {
		return false
	}
	for _, file := range parsed.FileNames() {
		if sourceFileName.Test(file) && !declarationFileName.Test(file) && system.IsPathInsideOrEqual(directory, file) {
			return true
		}
	}
	return false
}

// CoveringConfig returns ok == false where TypeScript returns undefined.
//
// A folder inside a package is checked with the nearest ancestor config whose program includes
// files under it, searching no higher than the package or repository root. A folder that is itself
// that root has no ancestor config.
func CoveringConfig(fileSystem vfs.FS, directory string) (string, bool) {
	current := nodeResolve(directory)
	for !isPackageRoot(fileSystem, current) {
		parent := nodeDirname(current)
		if parent == current {
			return "", false
		}
		current = parent
		for _, name := range projectConfigs {
			candidate := nodeJoin(current, name)
			if isFileAt(fileSystem, candidate) && includesSourceUnder(fileSystem, candidate, directory) {
				return candidate, true
			}
		}
	}
	return "", false
}

// sourceSettingsDirectory takes the working directory that `path.resolve(project ?? '.')` reads from process.cwd().
//
// Empty changed-line scans still need project rule packs, even without a compiler program.
func sourceSettingsDirectory(fileSystem vfs.FS, currentDirectory string, project *string) string {
	selected := "."
	if project != nil {
		selected = *project
	}
	input := nodeResolve(currentDirectory, selected)
	if isFileAt(fileSystem, input) {
		return nodeDirname(input)
	}
	config, found := projectConfig(fileSystem, input, nil)
	if !found {
		config, found = CoveringConfig(fileSystem, input)
	}
	if found {
		return nodeDirname(config)
	}
	return input
}

func packagesByName(fileSystem vfs.FS, workspaceRoot string, patterns []string) *jskit.Map[string, string] {
	packages := jskit.NewMap[string, string]()
	resolvePath := defaultWorkspacePath(fileSystem, workspaceRoot)
	for _, directory := range packageDirectories(fileSystem, workspaceRoot, patterns, "", resolvePath) {
		// A sibling with an unreadable manifest cannot resolve an import by package name.
		caught(func() {
			if name, isString := readJson(fileSystem, resolvePath(nodeJoin(directory, "package.json")))["name"].(string); isString {
				packages.Set(name, directory)
			}
		})
	}
	return packages
}

// WorkspacePackagesAround maps each workspace package name of the monorepo around `directory` to its folder, so imports of
// a sibling package can resolve to its source before it is built or linked. A caller looking up
// many folders of one monorepo passes `packagesByRoot` to list its packages once.
func WorkspacePackagesAround(
	fileSystem vfs.FS,
	directory string,
	packagesByRoot *jskit.Map[string, *jskit.Map[string, string]],
) *jskit.Map[string, string] {
	for current := nodeResolve(directory); ; current = nodeDirname(current) {
		if IsTempRoot(fileSystem, current) {
			return jskit.NewMap[string, string]()
		}
		patterns := []string{}
		if isFileAt(fileSystem, nodeJoin(current, "package.json")) ||
			isFileAt(fileSystem, nodeJoin(current, "pnpm-workspace.yaml")) ||
			isFileAt(fileSystem, nodeJoin(current, "lerna.json")) {
			patterns = workspacePatterns(fileSystem, current, nil)
		}
		if len(patterns) > 0 {
			var packages *jskit.Map[string, string]
			if packagesByRoot != nil {
				packages, _ = packagesByRoot.Get(current)
			}
			if packages == nil {
				packages = packagesByName(fileSystem, current, patterns)
			}
			if packagesByRoot != nil {
				packagesByRoot.Set(current, packages)
			}
			return packages
		}
		if nodeDirname(current) == current {
			return jskit.NewMap[string, string]()
		}
	}
}

var (
	sourceExtensions = []string{".ts", ".tsx", ".mts", ".cts"}
	builtFolder      = jsre.MustCompile(`^(?:dist|build|lib|out)\/`, "")
	leadingDotSlash  = jsre.MustCompile(`^\.\/`, "")
	entryExtension   = jsre.MustCompile(`(?:\.d)?\.[cm]?[jt]sx?$`, "")
)

// WorkspaceSourceEntry returns ok == false where TypeScript returns undefined.
//
// The source file behind a workspace package entry, for a package that is not built or linked yet:
// its declared types or main entry moved from the build folder to src/, then src/index and index. A
// subpath maps into src/ or the package folder.
func WorkspaceSourceEntry(fileSystem vfs.FS, directory string, subpath string) (string, bool) {
	stems := []string{nodeJoin("src", subpath), subpath}
	if subpath == "" {
		manifest := map[string]any{}
		if caught(func() {
			packageFile := nodeJoin(directory, "package.json")
			if read := readJson(fileSystem, &packageFile); read != nil {
				manifest = read
			}
		}) {
			manifest = map[string]any{}
		}
		stems = []string{}
		for _, field := range []string{"types", "typings", "main"} {
			entry, isString := manifest[field].(string)
			if !isString {
				continue
			}
			stem := entryExtension.Replace(leadingDotSlash.Replace(entry, func(*jsre.Match) string { return "" }), func(*jsre.Match) string { return "" })
			stems = append(stems, builtFolder.Replace(stem, func(*jsre.Match) string { return "src/" }), stem)
		}
		stems = append(stems, "src/index", "index")
	}
	resolvedRoot := nodeResolve(directory)
	suffixes := append([]string{}, sourceExtensions...)
	for _, extension := range sourceExtensions {
		suffixes = append(suffixes, "/index"+extension)
	}
	for _, stem := range stems {
		if strings.Contains(stem, "\x00") {
			continue
		}
		for _, suffix := range suffixes {
			candidate := nodeResolve(resolvedRoot, stem+suffix)
			relative := nodeRelative(resolvedRoot, candidate)
			if relative == "" || relative == ".." || strings.HasPrefix(relative, "../") || nodeIsAbsolute(relative) {
				continue
			}
			if isFileAt(fileSystem, candidate) {
				return candidate, true
			}
		}
	}
	return "", false
}

// selectWorkspaces takes the working directory as `caller`, where TypeScript defaults it to process.cwd(). The
// workspaces are values here, so a repeated one is chosen once per position.
//
// A selector is a package name or a path to its folder, relative to the working directory or to the
// root.
func selectWorkspaces[Workspace namedWorkspace](
	fileSystem vfs.FS,
	packages []Workspace,
	root string,
	selectors []string,
	caller string,
) []Workspace {
	withinBoundary := workspaceBoundary(fileSystem, root)
	contained := []Workspace{}
	containedIndexes := []int{}
	for index, workspace := range packages {
		if withinBoundary(workspace.workspaceDirectory()) {
			contained = append(contained, workspace)
			containedIndexes = append(containedIndexes, index)
		}
	}
	if len(selectors) == 0 {
		return contained
	}
	chosen := map[int]bool{}
	for _, selector := range selectors {
		resolvedCandidates := []string{nodeResolve(caller, selector), nodeResolve(root, selector)}
		candidates := jskit.NewSet[string]()
		realCandidates := jskit.NewSet[string]()
		for _, candidate := range resolvedCandidates {
			candidates.Add(system.FileKey(candidate))
		}
		for _, candidate := range resolvedCandidates {
			if withinBoundary(candidate) {
				realCandidates.Add(system.FileKey(RealDirectory(fileSystem, candidate)))
			}
		}
		matched := []int{}
		for position, workspace := range contained {
			directory := workspace.workspaceDirectory()
			if workspace.workspaceName() == selector ||
				candidates.Has(system.FileKey(directory)) ||
				realCandidates.Has(system.FileKey(RealDirectory(fileSystem, directory))) {
				matched = append(matched, position)
			}
		}
		if len(matched) == 0 {
			matched = append(matched, unscopedMatchIndexes(contained, selector)...)
		}
		if len(matched) == 0 {
			throwError(unmatchedWorkspaceMessage(selector, contained))
		}
		for _, position := range matched {
			chosen[containedIndexes[position]] = true
		}
	}
	selected := []Workspace{}
	for index, workspace := range packages {
		if chosen[index] {
			selected = append(selected, workspace)
		}
	}
	return selected
}

var implementationSource = jsre.MustCompile(`(?<!\.d)\.[cm]?[jt]sx?$`, "i")

// nestedConfigLookup returns, for a file, the nearest sub-folder of the package holding a source with its own
// tsconfig.json or jsconfig.json, found on disk so a git-ignored config counts too; ok is false where TypeScript
// returns undefined.
// Siblings share the same nearest config. Keep the cache local to this inventory so the
// next scan immediately sees a newly added or removed config.
func nestedConfigLookup(fileSystem vfs.FS, directory string) func(file string) (string, bool) {
	packageRoot := nodeResolve(directory)
	type ownerResult struct {
		folder string
		found  bool
	}
	owners := map[string]ownerResult{}
	var owner func(folder string) (string, bool)
	owner = func(folder string) (string, bool) {
		if folder == packageRoot || folder == nodeDirname(folder) {
			return "", false
		}
		if known, cached := owners[folder]; cached {
			return known.folder, known.found
		}
		result := ownerResult{}
		if _, hasConfig := projectConfig(fileSystem, folder, nil); hasConfig {
			result = ownerResult{folder: folder, found: true}
		} else {
			result.folder, result.found = owner(nodeDirname(folder))
		}
		owners[folder] = result
		return result.folder, result.found
	}
	return func(file string) (string, bool) {
		return owner(nodeDirname(nodeResolve(packageRoot, file)))
	}
}

// Whether the package publishes code of its own, rather than only holding its workspace packages.
// Only Node's own entry fields count: `module` and `browser` are bundler hints, and `browser` can
// merely replace or disable dependencies.
func hasOwnEntry(manifest map[string]any) bool {
	for _, field := range []string{"main", "exports", "bin"} {
		if hasField(manifest, field) {
			return true
		}
	}
	return false
}

func workspaceFolderExclusions(fileSystem vfs.FS, directory string, patterns []string) []string {
	folders := packageDirectories(fileSystem, directory, patterns, "", nil)
	exclusions := make([]string, len(folders))
	for index, folder := range folders {
		exclusions[index] = system.RelativePosix(directory, folder)
	}
	return exclusions
}

type WorkspaceFileInventory func(directory string, exclude []string) []string

// WorkspacesWorkspaceFileInventory is workspaceFileInventory.
func WorkspacesWorkspaceFileInventory(fileSystem vfs.FS, root string, shareRepositoryListings bool) WorkspaceFileInventory {
	if !shareRepositoryListings {
		return listFilesInventory(fileSystem)
	}
	gitEntries := system.WorkspaceGitEntries(fileSystem, root)
	return func(directory string, exclude []string) []string {
		return listFiles(fileSystem, directory, exclude, gitEntries)
	}
}

// listFilesInventory is `listFiles` as a WorkspaceFileInventory.
func listFilesInventory(fileSystem vfs.FS) WorkspaceFileInventory {
	return func(directory string, exclude []string) []string {
		return listFiles(fileSystem, directory, exclude, nil)
	}
}

type configlessCoverageResult struct {
	sources        []string
	skippedSources []string
}

// configlessCoverage returns nil where TypeScript returns undefined; a nil inventory is its default, listFiles.
//
// The sources of a Node package without a config of its own, which are checked with the standalone
// defaults (ES2022, NodeNext). A workspace root keeps to its packages' configs unless it publishes
// code of its own, which is then checked outside the package folders. A source under a sub-folder's
// own tsconfig.json or jsconfig.json needs that config's settings, such as paths and decorators, so
// that folder is left out rather than checked with defaults that would misread it and let fixes
// through.
func configlessCoverage(fileSystem vfs.FS, directory string, inventory WorkspaceFileInventory) *configlessCoverageResult {
	if inventory == nil {
		inventory = listFilesInventory(fileSystem)
	}
	manifestFile := nodeJoin(directory, "package.json")
	if !isFileAt(fileSystem, manifestFile) {
		return nil
	}
	if _, hasConfig := projectConfig(fileSystem, directory, nil); hasConfig {
		return nil
	}
	patterns := workspacePatterns(fileSystem, directory, nil)
	if len(patterns) > 0 && !hasOwnEntry(readJson(fileSystem, &manifestFile)) {
		return nil
	}
	packageFolders := workspaceFolderExclusions(fileSystem, directory, patterns)
	nestedConfig := nestedConfigLookup(fileSystem, directory)
	sources := []string{}
	skippedSources := []string{}
	for _, file := range inventory(directory, packageFolders) {
		if !implementationSource.Test(file) {
			continue
		}
		if _, nested := nestedConfig(file); nested {
			skippedSources = append(skippedSources, nodeResolve(directory, file))
		} else {
			sources = append(sources, nodeResolve(directory, file))
		}
	}
	return &configlessCoverageResult{sources: sources, skippedSources: skippedSources}
}

// UnconfiguredFolderSources are the sources of a config's folder when the configs it references are not generated yet, checked with the same
// standalone defaults as a package without a config. Sub-folders with a config of their own are left to it.
// `isExtraSource` admits files such as Vue components that the caller's program can read.
func UnconfiguredFolderSources(fileSystem vfs.FS, directory string, isExtraSource func(file string) bool) []string {
	nestedConfig := nestedConfigLookup(fileSystem, directory)
	sources := []string{}
	for _, file := range listFilesInventory(fileSystem)(directory, nil) {
		if !implementationSource.Test(file) && !isExtraSource(file) {
			continue
		}
		if _, nested := nestedConfig(file); !nested {
			sources = append(sources, nodeResolve(directory, file))
		}
	}
	return sources
}

// configlessSources returns nil where TypeScript returns undefined.
func configlessSources(fileSystem vfs.FS, directory string) []string {
	coverage := configlessCoverage(fileSystem, directory, nil)
	if coverage == nil || len(coverage.sources) == 0 {
		return nil
	}
	return coverage.sources
}

// requireCompleteConfiglessSources: a nil `skipped` is the default, the skipped sources of configlessCoverage.
//
// A skipped nested project may contain callers affected by edits to the loose files.
func requireCompleteConfiglessSources(fileSystem vfs.FS, directory string, skipped []string) {
	if skipped == nil {
		if coverage := configlessCoverage(fileSystem, directory, nil); coverage != nil {
			skipped = coverage.skippedSources
		}
	}
	if len(skipped) > 0 {
		throwError("No tsconfig.json or jsconfig.json in " + directory + " covers the sources under nested project configs. Run loadwise fix from the project folder, or add a tsconfig.json or jsconfig.json there. No fixes applied.")
	}
}

type workspaceRootSourcesResult struct {
	name           string
	directory      string
	sources        []string
	skippedSources []string
}

// workspaceRootSources returns nil where TypeScript returns undefined. A workspace root that publishes code of its
// own, as a workspace checked beside its packages.
func workspaceRootSources(fileSystem vfs.FS, root string, inventory WorkspaceFileInventory) *workspaceRootSourcesResult {
	if len(workspacePatterns(fileSystem, root, nil)) == 0 {
		return nil
	}
	coverage := configlessCoverage(fileSystem, root, inventory)
	if coverage == nil {
		return nil
	}
	packageFile := nodeJoin(root, "package.json")
	name, isString := readJson(fileSystem, &packageFile)["name"].(string)
	if !isString {
		name = "."
	}
	return &workspaceRootSourcesResult{name: name, directory: root, sources: coverage.sources, skippedSources: coverage.skippedSources}
}

// Whether a monorepo root has a package the source checkers can read, with its own config or without.
func hasWorkspaceSources(fileSystem vfs.FS, root string) bool {
	workspaces := discoverWorkspaces(fileSystem, root, nil, "")
	if len(workspaces.Packages) > 0 {
		return true
	}
	for _, workspace := range workspaces.WithoutConfig {
		if hasConfiglessProjects(fileSystem, workspace.Directory) {
			return true
		}
	}
	return false
}

// A package without a config that has loose sources, or admin/server folders with configs of their own.
func hasConfiglessProjects(fileSystem vfs.FS, directory string) bool {
	coverage := configlessCoverage(fileSystem, directory, nil)
	if coverage == nil {
		return false
	}
	return len(coverage.sources) > 0 || len(nestedProjectCoverage(fileSystem, directory, coverage.skippedSources).configs) > 0
}

// Why the source checkers find nothing to read in a folder without a config, which has no workspace
// sources and no configless sources: the clause after "no tsconfig.json or jsconfig.json in <folder>".
func missingSourcesDetail(fileSystem vfs.FS, directory string) string {
	if !isFileAt(fileSystem, nodeJoin(directory, "package.json")) {
		return ""
	}
	if len(workspacePatterns(fileSystem, directory, nil)) > 0 {
		return missingWorkspaceSourcesDetail(fileSystem, directory)
	}
	for _, file := range listFilesInventory(fileSystem)(directory, nil) {
		if implementationSource.Test(file) {
			return ", whose sources sit under sub-folders with their own tsconfig.json or jsconfig.json"
		}
	}
	return ", which has no JavaScript or TypeScript sources"
}

// Sources left out for a nested config exist, so they are named rather than reported as absent.
func missingWorkspaceSourcesDetail(fileSystem vfs.FS, root string) string {
	hasSkippedSources := func(directory string) bool {
		coverage := configlessCoverage(fileSystem, directory, nil)
		return coverage != nil && len(coverage.skippedSources) > 0
	}
	nested := "sit under sub-folders with their own tsconfig.json or jsconfig.json"
	rootDetail := "a workspace root without a main, exports or bin entry of its own"
	packageFile := nodeJoin(root, "package.json")
	if hasOwnEntry(readJson(fileSystem, &packageFile)) {
		if hasSkippedSources(root) {
			rootDetail = "a workspace root whose own sources " + nested
		} else {
			rootDetail = "a workspace root with no sources to check outside its workspace packages"
		}
	}
	packageDetail := "no workspace package has sources to check"
	for _, workspace := range discoverWorkspaces(fileSystem, root, nil, "").WithoutConfig {
		if hasSkippedSources(workspace.Directory) {
			packageDetail = "workspace package sources " + nested
			break
		}
	}
	return ", " + rootDetail + ", and " + packageDetail
}

type workspacePackageCoverageResult struct {
	container      bool
	sources        []string
	skippedSources []string
	configs        []string
}

// Check which files a selected package leaves to nested workspaces, accounting for children
// selected independently by the outer workspace.
func workspacePackageCoverage(
	fileSystem vfs.FS,
	directory string,
	selectedDirectories []string,
	inventory WorkspaceFileInventory,
) workspacePackageCoverageResult {
	coverage := configlessCoverage(fileSystem, directory, inventory)
	children := packageDirectories(fileSystem, directory, workspacePatterns(fileSystem, directory, nil), "", nil)
	selectedChildren := []string{}
	for _, child := range selectedDirectories {
		if child != directory && system.IsPathInsideOrEqual(directory, child) {
			selectedChildren = append(selectedChildren, child)
		}
	}
	outsideSelectedChildren := func(file string) bool {
		for _, child := range selectedChildren {
			if system.IsPathInsideOrEqual(child, file) {
				return false
			}
		}
		return true
	}
	insideChild := func(file string) bool {
		for _, child := range children {
			if system.IsPathInsideOrEqual(child, file) {
				return true
			}
		}
		return false
	}

	nestedWorkspaceSkips := []string{}
	if coverage == nil || len(children) > 0 {
		for _, file := range inventory(directory, nil) {
			if !implementationSource.Test(file) {
				continue
			}
			absolute := nodeResolve(directory, file)
			if outsideSelectedChildren(absolute) && (coverage == nil || insideChild(absolute)) {
				nestedWorkspaceSkips = append(nestedWorkspaceSkips, absolute)
			}
		}
	}
	skippedSources := []string{}
	sources := []string{}
	if coverage != nil {
		for _, file := range coverage.skippedSources {
			if outsideSelectedChildren(file) {
				skippedSources = append(skippedSources, file)
			}
		}
		for _, file := range coverage.sources {
			if outsideSelectedChildren(file) {
				sources = append(sources, file)
			}
		}
	}
	nested := nestedProjectCoverage(fileSystem, directory, skippedSources)
	return workspacePackageCoverageResult{
		container:      len(nestedWorkspaceSkips) > 0,
		sources:        sources,
		skippedSources: append(append([]string{}, nested.skippedSources...), nestedWorkspaceSkips...),
		configs:        nested.configs,
	}
}

// A package without a config of its own, split into `admin` and `server` folders that each have one, as
// Strapi plugins are, is checked through those folders' configs. Their sources are then theirs to check, as a
// package's own config decides which of its sources are checked; a source under a deeper config stays skipped.
var nestedProjectFolders = []string{"admin", "server"}

type nestedProjectCoverageResult struct {
	configs        []string
	skippedSources []string
}

func nestedProjectCoverage(fileSystem vfs.FS, directory string, skippedSources []string) nestedProjectCoverageResult {
	lookup := nestedConfigLookup(fileSystem, directory)
	// An undefined owner is "", which no covered folder equals.
	owners := make([]string, len(skippedSources))
	for index, file := range skippedSources {
		owners[index], _ = lookup(file)
	}
	covered := []string{}
	for _, folderName := range nestedProjectFolders {
		folder := nodeResolve(directory, folderName)
		for _, owner := range owners {
			if owner == folder {
				covered = append(covered, folder)
				break
			}
		}
	}
	configs := []string{}
	for _, folder := range covered {
		if config, found := projectConfig(fileSystem, folder, nil); found {
			configs = append(configs, config)
		}
	}
	remaining := []string{}
	for index, file := range skippedSources {
		isCovered := false
		for _, folder := range covered {
			if folder == owners[index] {
				isCovered = true
				break
			}
		}
		if !isCovered {
			remaining = append(remaining, file)
		}
	}
	return nestedProjectCoverageResult{configs: configs, skippedSources: remaining}
}

// Packages without a config whose sources cannot all be checked with the standalone defaults.
func uncheckedWorkspaces(fileSystem vfs.FS, root string) []WorkspaceDirectory {
	workspaces := discoverWorkspaces(fileSystem, root, nil, "")
	inventory := WorkspacesWorkspaceFileInventory(fileSystem, root, len(workspaces.WithoutConfig) > 1)
	directories := []string{}
	for _, workspace := range workspaces.Packages {
		directories = append(directories, workspace.Directory)
	}
	for _, workspace := range workspaces.WithoutConfig {
		directories = append(directories, workspace.Directory)
	}
	unchecked := []WorkspaceDirectory{}
	for _, workspace := range workspaces.WithoutConfig {
		if len(workspacePackageCoverage(fileSystem, workspace.Directory, directories, inventory).skippedSources) > 0 {
			unchecked = append(unchecked, workspace)
		}
	}
	return unchecked
}

func requireCompleteWorkspaceSources(unchecked []WorkspaceDirectory) {
	if len(unchecked) > 0 {
		names := make([]string, len(unchecked))
		for index, workspace := range unchecked {
			names[index] = workspace.Name
		}
		throwError("Workspace packages are missing a source config: " + strings.Join(names, ", ") + ". No fixes applied.")
	}
}

const (
	missingFileCode    = 6053
	unreadableFileCode = 5083
)

// generatedConfigEntry is one `[folder, hint]` pair of generatedConfigHints.
type generatedConfigEntry struct {
	folder *jsre.Regexp
	hint   string
}

// Framework tooling writes these folders on install or build, so a fresh checkout lacks the configs
// inside; each names the command that regenerates it.
var generatedConfigHints = []generatedConfigEntry{
	{jsre.MustCompile(`(?:^|[\\/])\.nuxt[\\/]`, ""), "Run `nuxi prepare` for full coverage."},
	{jsre.MustCompile(`(?:^|[\\/])\.svelte-kit[\\/]`, ""), "Run `svelte-kit sync` for full coverage."},
	{jsre.MustCompile(`(?:^|[\\/])\.astro[\\/]`, ""), "Run `astro sync` for full coverage."},
	{jsre.MustCompile(`(?:^|[\\/])\.nitro[\\/]`, ""), "Run `nitro prepare` for full coverage."},
	{jsre.MustCompile(`(?:^|[\\/])\.next[\\/]`, ""), "Run `next typegen` for full coverage."},
	{jsre.MustCompile(`(?:^|[\\/])\.output[\\/]`, ""), "Run the framework build for full coverage."},
	{jsre.MustCompile(`(?:^|[\\/])\.react-router[\\/]`, ""), "Run `react-router typegen` for full coverage."},
}

// IsGeneratedConfigPath is isGeneratedConfigPath.
//
// A missing non-relative tsconfig base (`"extends": "@org/tsconfig/base.json"`) is a package that
// is not installed, and an unreadable base inside a generated folder (`./.nuxt/tsconfig.json`) is
// a project that was never prepared; any other missing relative base or input file stays fatal.
func IsGeneratedConfigPath(filename string) bool {
	for _, hint := range generatedConfigHints {
		if hint.folder.Test(filename) {
			return true
		}
	}
	return false
}

var (
	quotedName       = jsre.MustCompile(`'([^']+)'`, "")
	relativeOrRooted = jsre.MustCompile(`^(?:\.|\/|[a-z]:)`, "i")
)

// flattenDiagnosticMessageText is ts.flattenDiagnosticMessageText(diagnostic.messageText, ' '): the message, then each
// chained message after a separator and two spaces of indent per level.
func flattenDiagnosticMessageText(diagnostic *ast.Diagnostic, newLine string, indent int) string {
	result := ""
	if indent > 0 {
		result += newLine + strings.Repeat("  ", indent)
	}
	result += diagnostic.Localize(locale.Default)
	for _, next := range diagnostic.MessageChain() {
		result += flattenDiagnosticMessageText(next, newLine, indent+1)
	}
	return result
}

// MissingPackageBase returns ok == false where TypeScript returns undefined.
func MissingPackageBase(diagnostic *ast.Diagnostic) (string, bool) {
	match := quotedName.Exec(flattenDiagnosticMessageText(diagnostic, " ", 0))
	if match == nil {
		return "", false
	}
	missing, _ := match.Group(1)
	if diagnostic.Code() == unreadableFileCode {
		if IsGeneratedConfigPath(missing) {
			return missing, true
		}
		return "", false
	}
	if diagnostic.Code() != missingFileCode {
		return "", false
	}
	if !relativeOrRooted.Test(missing) {
		return missing, true
	}
	return "", false
}

// GeneratedConfigHint names the command that generates a missing base so the note tells the user how to regain
// coverage. `found` is false for TypeScript's undefined, so MissingPackageBase's result can be passed straight in.
func GeneratedConfigHint(base string, found bool) string {
	if !found {
		return ""
	}
	for _, hint := range generatedConfigHints {
		if hint.folder.Test(base) {
			return hint.hint
		}
	}
	return ""
}

// listFiles is system.ListFiles, which throws in TypeScript and returns an error here.
func listFiles(fileSystem vfs.FS, directory string, exclude []string, gitEntries model.GitEntrySource) []string {
	files, err := system.ListFiles(fileSystem, directory, exclude, nil, gitEntries, nil)
	if err != nil {
		throwError(err.Error())
	}
	return files
}
