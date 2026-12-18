package reportcontext

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"sync"

	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/internal/vfs/osvfs"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

// projectFiles answers the questions the TypeScript engine asks the disk about where a file lives: the nearest
// manifest, the repository root, the package profile. The TypeScript caches (project-root.ts, execution-context.ts,
// node-fs-context.ts, review-context.ts) are module-level maps cleared per synchronous batch; here one program owns
// one instance, so every probe goes through that program's file system and is recorded for its outcome cache.
type projectFiles struct {
	fs               vfs.FS
	currentDirectory string

	exists         map[string]bool
	tempRoots      map[string]bool
	packageRoots   map[string]packageRootAnswer
	workspaceRoots map[string]string
	prefixes       map[string]string
	scopes         map[string]workspaceFileScope
	profiles       map[string]*packageProfile
	relatives      map[string]string
	scoped         map[string]scopedPath
	temporaryRoot  *string
}

type packageRootAnswer struct {
	root  string
	found bool
}

type scopedPath struct {
	path  string
	found bool
}

// workspaceFileScope is WorkspaceFileScope of execution-context.ts.
type workspaceFileScope struct {
	scopedPath string
	testKind   string
}

// packageProfile is the part of PackageProfile of execution-context.ts that classification reads.
type packageProfile struct {
	bins          map[string]bool
	hasBin        bool
	hasServerDeps bool
	hasUIDeps     bool
}

var projectFilesKey = rule.NewKey[*projectFiles]("reportcontext.project-files")

func newProjectFiles(fileSystem vfs.FS, currentDirectory string) *projectFiles {
	return &projectFiles{
		fs:               fileSystem,
		currentDirectory: currentDirectory,
		exists:           map[string]bool{},
		tempRoots:        map[string]bool{},
		packageRoots:     map[string]packageRootAnswer{},
		workspaceRoots:   map[string]string{},
		prefixes:         map[string]string{},
		scopes:           map[string]workspaceFileScope{},
		profiles:         map[string]*packageProfile{},
		relatives:        map[string]string{},
		scoped:           map[string]scopedPath{},
	}
}

// projectFilesOf returns the probe cache of the context's program. A standalone file has no program, so it gets a
// cache that lives for the call.
func projectFilesOf(context *rule.Context) *projectFiles {
	create := func() *projectFiles { return newProjectFiles(context.FS(), context.Scan.CurrentDirectory) }
	if context.Program == nil {
		return create()
	}
	return projectFilesKey.InProgram(context.Program, create)
}

// Callers that have no context (IsTestSource) share one cache over the operating system's file system. Its reads are
// not recorded for any job, so callers should prefer the context variants.
var (
	fallbackMutex sync.Mutex
	fallbackFiles *projectFiles
)

func withFallbackFiles(use func(files *projectFiles)) {
	fallbackMutex.Lock()
	defer fallbackMutex.Unlock()
	if fallbackFiles == nil {
		workingDirectory, _ := os.Getwd()
		fallbackFiles = newProjectFiles(osvfs.FS(), normalizeSlashes(workingDirectory))
	}
	use(fallbackFiles)
}

var (
	projectMarkers          = []string{"package.json", "tsconfig.json", "jsconfig.json", ".git"}
	workspaceBoundaryMarker = []string{"package.json", "pnpm-workspace.yaml", "lerna.json", ".git"}
	rootRelativeMarkers     = []string{"package.json", "tsconfig.json", "jsconfig.json"}
	gitMarker               = []string{".git"}
	manifestMarker          = []string{"package.json"}
)

// safeExists is safeExists of lib/shared/project-root.ts: fs.existsSync, true for files and folders.
func (files *projectFiles) safeExists(target string) bool {
	if known, ok := files.exists[target]; ok {
		return known
	}
	found := files.fs.FileExists(target) || files.fs.DirectoryExists(target)
	files.exists[target] = found
	return found
}

func (files *projectFiles) hasMarker(directory string, markers []string) bool {
	for _, marker := range markers {
		if files.safeExists(joinPath(directory, marker)) {
			return true
		}
	}
	return false
}

// realDirectory is realDirectory of project-root.ts: the real spelling of an existing folder.
func (files *projectFiles) realDirectory(directory string) string {
	return normalizeSlashes(files.fs.Realpath(directory))
}

func (files *projectFiles) sameDirectory(left string, right string) bool {
	if files.fs.UseCaseSensitiveFileNames() {
		return left == right
	}
	return strings.EqualFold(left, right)
}

// isTempRoot is isTempRoot of project-root.ts: a folder that resolves to the operating system's temporary folder
// stops upward project walks.
func (files *projectFiles) isTempRoot(directory string) bool {
	if known, ok := files.tempRoots[directory]; ok {
		return known
	}
	if files.temporaryRoot == nil {
		real := files.realDirectory(normalizeSlashes(os.TempDir()))
		files.temporaryRoot = &real
	}
	known := files.sameDirectory(files.realDirectory(directory), *files.temporaryRoot)
	files.tempRoots[directory] = known
	return known
}

// findPackageRoot is findPackageRoot of execution-context.ts (and projectRoot of review-context.ts, the same walk):
// the nearest folder with a project marker, never crossing the temporary folder.
func (files *projectFiles) findPackageRoot(directory string) (string, bool) {
	if known, ok := files.packageRoots[directory]; ok {
		return known.root, known.found
	}
	answer := packageRootAnswer{}
	if files.hasMarker(directory, projectMarkers) {
		answer = packageRootAnswer{root: directory, found: true}
	} else if !files.isTempRoot(directory) {
		if parent := parentDirectory(directory); parent != directory {
			answer.root, answer.found = files.findPackageRoot(parent)
		}
	}
	files.packageRoots[directory] = answer
	return answer.root, answer.found
}

// ancestorWithMarker is ancestorWithMarker of execution-context.ts. Its loop test compares with the folder the walk
// started from, as the TypeScript does.
func (files *projectFiles) ancestorWithMarker(directory string, markers []string) (string, bool) {
	current := parentDirectory(directory)
	for current != directory && !files.isTempRoot(current) {
		if files.hasMarker(current, markers) {
			return current, true
		}
		parent := parentDirectory(current)
		if parent == current {
			break
		}
		current = parent
	}
	return "", false
}

// relativePathInProject is relativePathInProject of execution-context.ts, with forward slashes.
func (files *projectFiles) relativePathInProject(fileName string) string {
	if known, ok := files.relatives[fileName]; ok {
		return known
	}
	resolved := resolvePath("", fileName)
	relative := baseName(resolved)
	if root, found := files.findPackageRoot(parentDirectory(resolved)); found {
		relative = rule.RelativePosix(root, resolved)
	}
	files.relatives[fileName] = relative
	return relative
}

// workspaceProjectRoot is workspaceProjectRoot of execution-context.ts: a config without a manifest is its own project
// unless its location supplies test ownership.
func (files *projectFiles) workspaceProjectRoot(projectRoot string) string {
	if known, ok := files.workspaceRoots[projectRoot]; ok {
		return known
	}
	root := projectRoot
	for !files.safeExists(joinPath(root, "package.json")) && !files.safeExists(joinPath(root, ".git")) {
		parent := parentDirectory(root)
		outer, found := "", false
		if parent != root {
			outer, found = files.findPackageRoot(parent)
		}
		if !found {
			root = projectRoot
			break
		}
		root = outer
	}
	if root != projectRoot {
		configPath := rule.RelativePosix(root, projectRoot) + "/"
		suppliesTestOwnership := nestedFixtureDirectory.MatchString(configPath) ||
			testDirectoryPattern.MatchString(configPath) || e2eDirectoryPattern.MatchString(configPath)
		if !suppliesTestOwnership && files.declaredHelperWorkspaceRole(root) == "" {
			root = projectRoot
		}
	}
	files.workspaceRoots[projectRoot] = root
	return root
}

// declaredHelperWorkspaceRole is declaredHelperWorkspaceRole of execution-context.ts; "" is undefined.
func (files *projectFiles) declaredHelperWorkspaceRole(directory string) string {
	packageName := baseName(directory)
	helperName := ""
	if testHelperDirectoryPattern.MatchString(packageName + "/") {
		helperName = packageName
	}
	if (helperName == "" && !qualityWorkspaceRole.MatchString(normalizeSlashes(directory))) ||
		files.safeExists(joinPath(directory, ".git")) {
		return ""
	}
	boundary, found := files.ancestorWithMarker(directory, workspaceBoundaryMarker)
	for found {
		role := helperName
		if match := qualityWorkspaceRole.FindStringSubmatch(rule.RelativePosix(boundary, directory)); match != nil {
			role = match[1]
		}
		if role != "" && files.isDeclaredWorkspace(boundary, directory) {
			return role
		}
		if files.safeExists(joinPath(boundary, ".git")) {
			return ""
		}
		boundary, found = files.ancestorWithMarker(boundary, workspaceBoundaryMarker)
	}
	return ""
}

// isDeclaredWorkspace is isDeclaredWorkspace of execution-context.ts.
// TODO(port): lib/shared/workspaces.ts#declaredWorkspaceDirectories — the workspace globs of package.json,
// pnpm-workspace.yaml and lerna.json are not read, so no folder counts as a declared workspace. That only matters for
// packages named like test helpers (test-utils, evals, sandbox) or placed under quality/testing.
func (files *projectFiles) isDeclaredWorkspace(boundary string, directory string) bool {
	return false
}

// workspacePackagePrefix is workspacePackagePrefix of execution-context.ts.
func (files *projectFiles) workspacePackagePrefix(root string) string {
	if known, ok := files.prefixes[root]; ok {
		return known
	}
	role := files.declaredHelperWorkspaceRole(root)
	if role == "" {
		if _, found := files.ancestorWithMarker(root, manifestMarker); found {
			role = baseName(root)
		}
	}
	prefix := ""
	if role != "" {
		prefix = role + "/"
	}
	files.prefixes[root] = prefix
	return prefix
}

// workspaceScopeForFile is workspaceScopeForFile of execution-context.ts.
func (files *projectFiles) workspaceScopeForFile(fileName string) workspaceFileScope {
	if known, ok := files.scopes[fileName]; ok {
		return known
	}
	resolved := resolvePath("", fileName)
	projectRoot, hasProject := files.findPackageRoot(parentDirectory(resolved))
	root, prefix := "", ""
	if hasProject {
		root = files.workspaceProjectRoot(projectRoot)
		prefix = files.workspacePackagePrefix(root)
	}
	scoped := baseName(resolved)
	if hasProject {
		scoped = rule.RelativePosix(root, resolved)
	}
	scopedPath := prefix + normalizeSlashes(scoped)
	pathKind := testPathKind(scopedPath)
	testKind := pathKind
	if pathKind != "fixture" && qualityWorkspaceRole.MatchString(prefix) {
		testKind = "helper"
	}
	scope := workspaceFileScope{scopedPath: scopedPath, testKind: testKind}
	files.scopes[fileName] = scope
	return scope
}

// testPathKindInProject is testPathKindInProject(file) of execution-context.ts without a relativeToScan callback;
// "" is undefined.
func (files *projectFiles) testPathKindInProject(file string) string {
	if !isAbsolutePath(file) {
		return testPathKind(file)
	}
	return files.workspaceScopeForFile(file).testKind
}

// testPathKindInScan is testPathKindInProject(file, rootRelativePath): a file with no package root is classified by its
// path inside the repository or scan folder.
func (files *projectFiles) testPathKindInScan(file string) string {
	if !isAbsolutePath(file) {
		return testPathKind(file)
	}
	if _, found := files.findPackageRoot(parentDirectory(resolvePath("", file))); !found {
		return testPathKind(files.rootRelativePath(file))
	}
	return files.workspaceScopeForFile(file).testKind
}

// ancestorWith is ancestorWith of node-fs-context.ts: the nearest folder, the start included, holding a marker.
func (files *projectFiles) ancestorWith(directory string, markers []string) (string, bool) {
	for current := directory; ; current = parentDirectory(current) {
		if files.hasMarker(current, markers) {
			return current, true
		}
		if parentDirectory(current) == current || files.isTempRoot(current) {
			return "", false
		}
	}
}

// tempProjectRoot is tempProjectRoot of node-fs-context.ts.
func (files *projectFiles) tempProjectRoot(directory string) (string, bool) {
	for current := directory; ; {
		parent := parentDirectory(current)
		if parent == current {
			return "", false
		}
		if files.isTempRoot(parent) {
			return current, true
		}
		current = parent
	}
}

// computeRootRelativePath is computeRootRelativePath of node-fs-context.ts.
func (files *projectFiles) computeRootRelativePath(fileName string) scopedPath {
	absolute := resolvePath("", fileName)
	directory := parentDirectory(absolute)
	if repositoryRoot, found := files.ancestorWith(directory, gitMarker); found {
		return scopedPath{path: rule.RelativePosix(repositoryRoot, absolute), found: true}
	}
	fromWorkingDirectory := rule.RelativePosix(files.currentDirectory, absolute)
	if !isOutsideRelative(fromWorkingDirectory) {
		return scopedPath{path: fromWorkingDirectory, found: true}
	}
	root, found := files.ancestorWith(directory, rootRelativeMarkers)
	if !found {
		root, found = files.tempProjectRoot(directory)
	}
	if !found {
		return scopedPath{}
	}
	return scopedPath{path: rule.RelativePosix(root, absolute), found: true}
}

// rootRelativePath is rootRelativePath of node-fs-context.ts: the file's path inside its repository, or the folder
// being scanned, so the folders above the project never count.
func (files *projectFiles) rootRelativePath(fileName string) string {
	known, ok := files.scoped[fileName]
	if !ok {
		known = files.computeRootRelativePath(fileName)
		files.scoped[fileName] = known
	}
	if known.found {
		return known.path
	}
	return baseName(fileName)
}

// relativeToProject is the function createProjectRelativizer of review-context.ts returns, with its result in forward
// slashes.
func (files *projectFiles) relativeToProject(file string, fromWorkingDirectoryWhenMarkerless bool) string {
	absolute := resolvePath("", file)
	root, found := files.findPackageRoot(parentDirectory(absolute))
	if found {
		return rule.RelativePosix(root, absolute)
	}
	if !fromWorkingDirectoryWhenMarkerless {
		return baseName(absolute)
	}
	relative := rule.RelativePosix(files.currentDirectory, absolute)
	if isAbsolutePath(relative) || relative == ".." || strings.HasPrefix(relative, "../") {
		return baseName(absolute)
	}
	return relative
}

var (
	serverPackageDependency = regexp.MustCompile(`^(?:express|fastify|koa|hono|@nestjs/|next|pg|prisma|@prisma/|typeorm|drizzle-orm|mongoose|sequelize|@mikro-orm/|@trpc/server)$`)
	uiPackageDependency     = regexp.MustCompile(`^(?:react|react-dom|vue|svelte|preact|solid-js|@angular/core)$`)
)

// packageProfileForRoot is packageProfileForRoot of execution-context.ts, for what classification reads. A missing or
// malformed manifest leaves the defaults, as the TypeScript's catch does.
// TODO(port): lib/shared/analysis/execution-context.ts#packageProfileForRoot — toolingEntries, privateEntry and hasNext
// are not read; only isPackageToolingEntry, privateNodeEntry and packageUsesNext need them.
func (files *projectFiles) packageProfileForRoot(root string) *packageProfile {
	if known, ok := files.profiles[root]; ok {
		return known
	}
	profile := &packageProfile{bins: map[string]bool{}}
	if text, ok := files.fs.ReadFile(joinPath(root, "package.json")); ok {
		files.readManifest(root, strings.TrimPrefix(text, "\ufeff"), profile)
	}
	files.profiles[root] = profile
	return profile
}

func (files *projectFiles) readManifest(root string, text string, profile *packageProfile) {
	var manifest map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &manifest) != nil {
		return
	}
	for _, entry := range binEntries(manifest["bin"]) {
		profile.bins[resolvePath(root, entry)] = true
	}
	profile.hasBin = len(profile.bins) > 0
	names := append(objectKeys(manifest["dependencies"]), objectKeys(manifest["peerDependencies"])...)
	for _, name := range names {
		profile.hasServerDeps = profile.hasServerDeps || serverPackageDependency.MatchString(name)
		profile.hasUIDeps = profile.hasUIDeps || uiPackageDependency.MatchString(name)
	}
}

// binEntries is the string entries of `bin`: a path, or an object of paths.
func binEntries(raw json.RawMessage) []string {
	var single string
	if json.Unmarshal(raw, &single) == nil {
		return []string{single}
	}
	var byName map[string]json.RawMessage
	if json.Unmarshal(raw, &byName) != nil {
		return nil
	}
	var entries []string
	for _, value := range byName {
		var entry string
		if json.Unmarshal(value, &entry) == nil {
			entries = append(entries, entry)
		}
	}
	return entries
}

// objectKeys is Object.keys(value) of a JSON object; anything else has none.
func objectKeys(raw json.RawMessage) []string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	return keys
}
