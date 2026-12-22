// Port of lib/shared/workspaces.ts.
// Finds the packages of a monorepo and the TypeScript config each one analyses with. Supports npm/yarn
// `workspaces` (array or { packages }), pnpm-workspace.yaml and lerna.json, with the globs of lib/shared/system/glob.ts.
package sharedcore

import (
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/locale"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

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

func containedWorkspacePath(withinBoundary func(filename string) bool) workspacePath {
	return func(filename string) *string {
		if withinBoundary(filename) {
			return &filename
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

type WorkspaceFileInventory func(directory string, exclude []string) []string

// WorkspacesWorkspaceFileInventory is workspaceFileInventory. `known`, which may be nil, has the Git listings the
// check already made.
func WorkspacesWorkspaceFileInventory(fileSystem vfs.FS, root string, shareRepositoryListings bool, known model.GitEntrySource) WorkspaceFileInventory {
	gitEntries := known
	if shareRepositoryListings {
		gitEntries = system.WorkspaceGitEntries(fileSystem, root, known)
	}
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
	files, err := system.ListFiles(fileSystem, directory, system.InventoryOptions{Exclude: exclude, GitEntries: gitEntries})
	if err != nil {
		throwError(err.Error())
	}
	return files
}
