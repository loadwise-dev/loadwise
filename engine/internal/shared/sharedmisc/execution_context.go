package sharedmisc

import (
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ExecutionRuntime is the primary runtime a source file runs in.
type ExecutionRuntime string

const (
	RuntimeNodeServer  ExecutionRuntime = "node-server"
	RuntimeBrowser     ExecutionRuntime = "browser"
	RuntimeCLITooling  ExecutionRuntime = "cli-tooling"
	RuntimeTestFixture ExecutionRuntime = "test-fixture"
	RuntimeUnknown     ExecutionRuntime = "unknown"
)

// ExecutionContext is the classification of one file with the reasons behind it.
type ExecutionContext struct {
	Runtime ExecutionRuntime
	Reasons []string
}

// TestPathKind is the kind of test a path names. The empty value is the TS `undefined`.
type TestPathKind string

const (
	TestPathNone          TestPathKind = ""
	TestPathTestFile      TestPathKind = "test-file"
	TestPathTestDirectory TestPathKind = "test-directory"
	TestPathFixture       TestPathKind = "fixture"
	TestPathHelper        TestPathKind = "helper"
	TestPathE2E           TestPathKind = "e2e"
)

// NodeEntry is the TS PrivateNodeEntry interface.
type NodeEntry struct {
	File string
	// Dependencies is peer, regular and optional dependencies merged in that order, first insertion position kept.
	Dependencies *jskit.Map[string, string]
}

var (
	testFilePattern            = jsre.MustCompile(`(?:[.-](?:i?(?:spec|test)|int-spec|test-d)|\.(?:client|server|unit|integration|browser|node|dom|component|visual)(?:test|spec))\.[cm]?[jt]sx?$`, "i")
	testDirectoryPattern       = jsre.MustCompile(`(?:^|\/)(?:tests?|specs?|__tests__|integration-tests?|test-d|type-tests|dtslint|test[-_]projects?|(?:[\w-]+-)?(?:acceptance|deploy|emulator|end-to-end|integration|regression|smoke|unit)-tests)\/|(?:^|\/)scripts\/(?:[^\/]+\/)*?[\w-]+-tests\/`, "i")
	testFixturePattern         = jsre.MustCompile(`(?:^|\/)(?:fixtures?|__fixtures__|__mocks__|__stories__|stories)\/`, "i")
	testHelperDirectoryPattern = jsre.MustCompile(`(?:^|\/)(?:(?:[\w-]+-)?(?:test-utils|evals?)|sandbox|evaluations?)\/`, "i")
	// The DefinitelyTyped layout: a package's type tests sit beside its declarations.
	typeTestFile           = jsre.MustCompile(`(?:^|\/)types\/tests\.ts$`, "i")
	nestedFixtureDirectory = jsre.MustCompile(`(?:^|\/)(?:fixtures?|__fixtures__|__tests__|__mocks__)\/`, "i")
	qualityWorkspaceRole   = jsre.MustCompile(`(?:^|\/)(quality\/(?:testing|environments)(?:\/.*)?)$`, "i")
	testHelperFilePattern  = jsre.MustCompile(
		`(?:^(?:vitest\.[^/]+\.setup|jest\.setup|playwright(?:-ct)?\.(?:config|setup))|(?:^|[._-])test[-_.]?(?:helpers?|utils?|setup|fixtures?))\.[cm]?[jt]sx?$`,
		"i",
	)
	e2eFilePattern      = jsre.MustCompile(`(?:[.-](?:ie2e|e2e(?:-ee|-spec|-test)?|cy)|\.[\w-]+e2e)\.[cm]?[jt]sx?$`, "i")
	e2eDirectoryPattern = jsre.MustCompile(`(?:^|\/)(?:e2e(?:_tests?|-tests)?|__e2e__|cypress|playwright)\/`, "i")
)

// HasTestCaseFileName reports whether the file name is a test or e2e case file.
func HasTestCaseFileName(file string) bool {
	return testFilePattern.Test(file) || e2eFilePattern.Test(file)
}

// TestPathKindOf is `testPathKind`: it classifies a path relative to its project, so ancestor directories do not
// influence the result.
func TestPathKindOf(file string) TestPathKind {
	return classifyTestPath(file, nil)
}

func testDirectoryKind(directory string) TestPathKind {
	switch {
	case directory == "":
		return TestPathNone
	case testFixturePattern.Test(directory):
		return TestPathFixture
	case testHelperDirectoryPattern.Test(directory):
		return TestPathHelper
	case e2eDirectoryPattern.Test(directory):
		return TestPathE2E
	case testDirectoryPattern.Test(directory):
		return TestPathTestDirectory
	}
	return TestPathNone
}

func classifyTestPath(file string, directories *rule.Memo[string, TestPathKind]) TestPathKind {
	normalized := normalizeSlashes(file)
	// Every directory pattern ends with a slash. Keep that slash, including when the input itself ends in one.
	directory := normalized[:strings.LastIndexByte(normalized, '/')+1]
	var directoryKind TestPathKind
	if directories == nil {
		directoryKind = testDirectoryKinds.get(directory, testDirectoryKind)
	} else {
		directoryKind = directories.Get(directory, func() TestPathKind { return testDirectoryKind(directory) })
	}
	if directoryKind == TestPathFixture || directoryKind == TestPathHelper {
		return directoryKind
	}
	nameKind := testNameKinds.get(posixBaseName(normalized), testNameKind)
	if nameKind == TestPathHelper {
		return TestPathHelper
	}
	if directoryKind == TestPathE2E || nameKind == TestPathE2E {
		return TestPathE2E
	}
	if nameKind == TestPathTestFile || typeTestFile.Test(normalized) {
		return TestPathTestFile
	}
	return directoryKind
}

// TestPathKindInProject is `testPathKindInProject`; `relativeToScan` is optional (nil).
func TestPathKindInProject(fileSystem vfs.FS, file string, relativeToScan func(file string) string) TestPathKind {
	return executionFilesForFS(fileSystem, nil).testPathKindInProject(file, relativeToScan)
}

// TestPathKindInProjectOf is TestPathKindInProject for a rule with a context: the probes of every file of the program
// share one cache, as the module-level maps of the TypeScript do within a batch.
func TestPathKindInProjectOf(context *rule.Context, file string, relativeToScan func(file string) string) TestPathKind {
	return executionFilesOf(context).testPathKindInProject(file, relativeToScan)
}

// TestPathRoots shares only ancestor marker answers across the workers of a
// single maintainability scan. Workspace reads stay on the worker's own FS.
type TestPathRoots struct {
	answers rule.Memo[string, packageRootAnswer]
}

func (roots *TestPathRoots) Kind(fileSystem vfs.FS, file, relative string) TestPathKind {
	program := rule.ProgramOfFS(fileSystem)
	if program == nil || program.FS != fileSystem || program.Scan == nil ||
		!program.Scan.SharesDiskAnswers || scanOf(fileSystem) != program.Scan {
		roots = nil
	}
	return executionFilesForFS(fileSystem, nil).testPathKindWithRoots(file, func(string) string { return relative }, roots)
}

func (files *executionFiles) testPathKindInProject(file string, relativeToScan func(file string) string) TestPathKind {
	return files.testPathKindWithRoots(file, relativeToScan, nil)
}

func (files *executionFiles) testPathKindWithRoots(file string, relativeToScan func(file string) string, roots *TestPathRoots) TestPathKind {
	if !isAbsolutePath(file) {
		return classifyTestPath(file, files.testDirectories)
	}
	if relativeToScan != nil {
		if _, found := files.nearestPackageRoot(parentDirectory(normalizeSlashes(file)), roots); !found {
			return classifyTestPath(relativeToScan(file), files.testDirectories)
		}
	}
	return files.workspaceScopeForFile(file).testKind
}

var (
	cliToolingPathPattern = jsre.MustCompile(
		`(?:^|\/)(?:tools?|scripts?|codemods?|release-notes[^/]*|bundler|startup)\/|(?:^|\/)(?:src|cli)\/commands?\/`, "i")
	createPackagePattern     = jsre.MustCompile(`^(?:packages\/(?:@[^/]+\/)?)?create-[\w-]+\/`, "i")
	browserPathPattern       = jsre.MustCompile(`(?:^|\/)(?:client-only|frontend|components|hooks|composables|views|apps\/(?:admin|dashboard)[^/]*)\/`, "i")
	serverRoutePattern       = jsre.MustCompile(`(?:^|\/)(?:app\/.*\/route|pages\/api\/.*)\.[cm]?[jt]s$`, "i")
	vendoredMinifiedPattern  = jsre.MustCompile(`(?:(?:^|\/)vendor\/)|(?:(?:[.-]min|\.dart)\.[cm]?js$)`, "i")
	serverPackageDependency  = jsre.MustCompile(`^(?:express|fastify|koa|hono|@nestjs\/|next|pg|prisma|@prisma\/|typeorm|drizzle-orm|mongoose|sequelize|@mikro-orm\/|@trpc\/server)$`, "")
	uiPackageDependency      = jsre.MustCompile(`^(?:react|react-dom|vue|svelte|preact|solid-js|@angular\/core)$`, "")
	jsxExtensionPattern      = jsre.MustCompile(`\.[jt]sx$`, "i")
	nodeShebangPattern       = jsre.MustCompile(`\bnode\b`, "")
	operatorScriptPattern    = jsre.MustCompile(`^(?:(?:pre|post)?(?:build|pack|package)|backup|copy|generate|seed)(?:[-_:]|$)`, "i")
	nodeScriptCommandPattern = jsre.MustCompile(
		`^\s*(?:node|tsx|ts-node)(?:\s+(?:-r|--require)\s+(?:"[^"]+"|'[^']+'|[\w@./-]+))*\s+("[^"]+"|'[^']+'|[\w@./-]+)\s*$`, "")
	scriptTokenPattern      = jsre.MustCompile(`(?:^|[\s"'=])([^\s"';&|]+)`, "g")
	assignmentPrefixPattern = jsre.MustCompile(`^[\w-]+=`, "")
	scriptFilePattern       = jsre.MustCompile(`^.+\.[cm]?[jt]sx?$`, "i")
	scriptExtensionPattern  = jsre.MustCompile(`\.[cm]?[jt]sx?$`, "i")
	outerQuotesPattern      = jsre.MustCompile(`^['"]|['"]$`, "g")
	privateMainPattern      = jsre.MustCompile(`\.[cm]?js$`, "i")
	generatedNamePattern    = jsre.MustCompile(`(?:^|\/)(?:__generated__|generated)\/|(?:^|\.)(?:generated|gen)\.[cm]?[jt]sx?$|\.min\.js$`, "i")
	typeScriptTailPattern   = jsre.MustCompile(`\.ts$`, "i")
)

var uiFrameworkImports = jskit.NewSet(
	"react",
	"react-dom",
	"preact",
	"vue",
	"svelte",
	"solid-js",
	"@angular/core",
	"next/navigation",
	"next/router",
	"client-only",
)

var serverImports = jskit.NewSet(
	"express",
	"fastify",
	"koa",
	"hono",
	"pg",
	"prisma",
	"@prisma/client",
	"typeorm",
	"drizzle-orm",
	"mongoose",
	"ioredis",
	"redis",
	"bullmq",
)

var (
	projectMarkers           = []string{"package.json", "tsconfig.json", "jsconfig.json", ".git"}
	workspaceBoundaryMarkers = []string{"package.json", "pnpm-workspace.yaml", "lerna.json", ".git"}
	manifestMarkers          = []string{"package.json"}
)

type packageProfile struct {
	privateEntry   *NodeEntry
	toolingEntries *jskit.Set[string]
	bins           *jskit.Set[string]
	hasBin         bool
	hasNext        bool
	hasServerDeps  bool
	hasUIDeps      bool
	// hasPageRenderer: a dependency draws into a browser page.
	hasPageRenderer bool
	// hasBrowserEntry: the manifest maps a module for browser bundles, so the package is more than its commands.
	hasBrowserEntry bool
}

type workspaceFileScope struct {
	scopedPath string
	testKind   TestPathKind
}

type packageRootAnswer struct {
	root  string
	found bool
}

// executionFiles holds the execution context caches. A program is one batch and records its own file system
// dependencies.
type executionFiles struct {
	fileSystem       vfs.FS
	currentDirectory string

	exists              map[string]bool
	tempRoots           map[string]bool
	packageRoots        map[string]packageRootAnswer
	workspaceRoots      map[string]string
	prefixes            map[string]string
	declaredDirectories map[string]map[string]bool
	testDirectories     *rule.Memo[string, TestPathKind]
	scopes              map[string]workspaceFileScope
	profiles            map[string]*packageProfile
	relatives           map[string]string
	// contexts caches the classification per source file, apart for a call with and without a program.
	contexts        [2]map[*ast.SourceFile]*ExecutionContext
	browserEvidence map[*ast.SourceFile]browserEvidence
}

var executionFilesKey = rule.NewKey[*executionFiles]("sharedmisc.execution-files")
var testDirectoriesKey = rule.NewKey[*rule.Memo[string, TestPathKind]]("sharedmisc.test-directories")

func newScanExecutionFiles(fileSystem vfs.FS, scan *rule.Scan) *executionFiles {
	files := newExecutionFiles(fileSystem, scan.CurrentDirectory)
	// Only the pattern result for a scoped directory is independent of the job's filesystem and overlays.
	files.testDirectories = testDirectoriesKey.InScan(scan, func() *rule.Memo[string, TestPathKind] {
		return &rule.Memo[string, TestPathKind]{}
	})
	return files
}

func newExecutionFiles(fileSystem vfs.FS, currentDirectory string) *executionFiles {
	return &executionFiles{
		fileSystem:          fileSystem,
		currentDirectory:    currentDirectory,
		exists:              map[string]bool{},
		tempRoots:           map[string]bool{},
		packageRoots:        map[string]packageRootAnswer{},
		workspaceRoots:      map[string]string{},
		prefixes:            map[string]string{},
		declaredDirectories: map[string]map[string]bool{},
		scopes:              map[string]workspaceFileScope{},
		profiles:            map[string]*packageProfile{},
		relatives:           map[string]string{},
		contexts:            [2]map[*ast.SourceFile]*ExecutionContext{{}, {}},
		browserEvidence:     map[*ast.SourceFile]browserEvidence{},
	}
}

// executionFilesOf is the probe cache of the context's program; a standalone file gets one that lives for the file.
func executionFilesOf(context *rule.Context) *executionFiles {
	create := func() *executionFiles { return newScanExecutionFiles(context.FS(), context.Scan) }
	if context.Program == nil {
		return executionFilesKey.InFile(context, create)
	}
	return executionFilesKey.InProgram(context.Program, create)
}

// A job's file system and rule contexts share one snapshot. Standalone calls, overlays and other compiler
// programs must not populate the job's cached paths or classifications.
func executionFilesForFS(fileSystem vfs.FS, compilerProgram *compiler.Program) *executionFiles {
	program := rule.ProgramOfFS(fileSystem)
	if program == nil || program.Scan == nil || program.FS != fileSystem ||
		(compilerProgram != nil && compilerProgram != program.TS) {
		return newExecutionFiles(fileSystem, currentDirectoryOf(fileSystem))
	}
	return executionFilesKey.InProgram(program, func() *executionFiles {
		return newScanExecutionFiles(fileSystem, program.Scan)
	})
}

func (files *executionFiles) resolve(file string) string {
	return resolvePath(files.currentDirectory, file)
}

func (files *executionFiles) safeExists(target string) bool {
	if known, ok := files.exists[target]; ok {
		return known
	}
	found := sharedcore.SafeExists(files.fileSystem, target)
	files.exists[target] = found
	return found
}

func (files *executionFiles) hasMarker(directory string, markers []string) bool {
	for _, marker := range markers {
		if files.safeExists(joinPath(directory, marker)) {
			return true
		}
	}
	return false
}

func (files *executionFiles) isTempRoot(directory string) bool {
	if known, ok := files.tempRoots[directory]; ok {
		return known
	}
	known := sharedcore.IsTempRoot(files.fileSystem, directory)
	files.tempRoots[directory] = known
	return known
}

// ancestorWithMarker's loop test compares with the folder the walk started from, as the TypeScript does.
func (files *executionFiles) ancestorWithMarker(directory string, markers []string) (string, bool) {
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

func (files *executionFiles) relativePathInProject(fileName string) string {
	if known, ok := files.relatives[fileName]; ok {
		return known
	}
	resolved := files.resolve(fileName)
	relative := baseName(resolved)
	if root, found := files.findPackageRoot(parentDirectory(resolved)); found {
		relative = normalizeSlashes(rule.RelativePosix(root, resolved))
	}
	files.relatives[fileName] = relative
	return relative
}

// workspaceProjectRoot: a config without a manifest is its own project unless its location supplies test ownership.
func (files *executionFiles) workspaceProjectRoot(projectRoot string) string {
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
		configPath := normalizeSlashes(rule.RelativePosix(root, projectRoot)) + "/"
		suppliesTestOwnership := nestedFixtureDirectory.Test(configPath) || testDirectoryPattern.Test(configPath) ||
			e2eDirectoryPattern.Test(configPath)
		if !suppliesTestOwnership && files.declaredHelperWorkspaceRole(root) == "" {
			root = projectRoot
		}
	}
	files.workspaceRoots[projectRoot] = root
	return root
}

func (files *executionFiles) isDeclaredWorkspace(boundary string, directory string) bool {
	directories, ok := files.declaredDirectories[boundary]
	if !ok {
		directories = files.sharedDeclaredDirectories(boundary)
		files.declaredDirectories[boundary] = directories
	}
	return directories[directory]
}

var declaredDirectoriesKey = rule.NewKey[*sync.Map]("sharedmisc.declared-directories") // boundary -> map[string]bool

// sharedDeclaredDirectories expands the workspace globs of a boundary once per scan where programs may share what
// they read. A program that met an unreadable folder noted it, and so must every other: such an answer is not shared.
func (files *executionFiles) sharedDeclaredDirectories(boundary string) map[string]bool {
	scan := scanOf(files.fileSystem)
	if scan == nil || !scan.SharesDiskAnswers {
		return declaredDirectorySet(files.fileSystem, boundary)
	}
	shared := declaredDirectoriesKey.InScan(scan, func() *sync.Map { return &sync.Map{} })
	if known, ok := shared.Load(boundary); ok {
		return known.(map[string]bool)
	}
	watched := &listingFailures{FS: files.fileSystem}
	directories := declaredDirectorySet(watched, boundary)
	if !watched.failed {
		shared.Store(boundary, directories)
	}
	return directories
}

func declaredDirectorySet(fileSystem vfs.FS, boundary string) map[string]bool {
	directories := map[string]bool{}
	// Contextual classification requires a readable declaration.
	if declared, thrown := declaredWorkspaceDirectories(fileSystem, boundary); !thrown {
		for _, entry := range declared {
			directories[entry] = true
		}
	}
	return directories
}

func scanOf(fileSystem vfs.FS) *rule.Scan {
	if carrier, ok := fileSystem.(interface{ LoadwiseScan() *rule.Scan }); ok {
		return carrier.LoadwiseScan()
	}
	return nil
}

// listingFailures notices a folder that could not be listed: only the walk of an apparently empty folder reports why
// (system.ReadChildDirectory).
type listingFailures struct {
	vfs.FS
	failed bool
}

func (watched *listingFailures) LoadwiseScan() *rule.Scan       { return scanOf(watched.FS) }
func (watched *listingFailures) LoadwiseProgram() *rule.Program { return rule.ProgramOfFS(watched.FS) }

func (watched *listingFailures) ReadFileBytes(path string) ([]byte, bool) {
	return rule.ReadFileBytes(watched.FS, path)
}

func (watched *listingFailures) WalkDir(root string, walk vfs.WalkDirFunc) error {
	return watched.FS.WalkDir(root, func(path string, entry vfs.DirEntry, err error) error {
		watched.failed = watched.failed || err != nil
		return walk(path, entry, err)
	})
}

// declaredHelperWorkspaceRole is the role of a declared helper workspace; "" is undefined.
func (files *executionFiles) declaredHelperWorkspaceRole(directory string) string {
	packageName := baseName(directory)
	helperName := ""
	if testHelperDirectoryPattern.Test(packageName + "/") {
		helperName = packageName
	}
	if (helperName == "" && !qualityWorkspaceRole.Test(normalizeSlashes(directory))) ||
		files.safeExists(joinPath(directory, ".git")) {
		return ""
	}
	boundary, found := files.ancestorWithMarker(directory, workspaceBoundaryMarkers)
	for found {
		role := helperName
		if match := qualityWorkspaceRole.Exec(normalizeSlashes(rule.RelativePosix(boundary, directory))); match != nil {
			if qualityRole, matched := match.Group(1); matched {
				role = qualityRole
			}
		}
		if role != "" && files.isDeclaredWorkspace(boundary, directory) {
			return role
		}
		if files.safeExists(joinPath(boundary, ".git")) {
			return ""
		}
		boundary, found = files.ancestorWithMarker(boundary, workspaceBoundaryMarkers)
	}
	return ""
}

// workspacePackagePrefix: a package basename keeps roles such as test-utils and release-notes-generator visible. Quality
// helpers can sit deeper in the workspace, so keep their declared role without using an ambient path.
func (files *executionFiles) workspacePackagePrefix(root string) string {
	if known, ok := files.prefixes[root]; ok {
		return known
	}
	role := files.declaredHelperWorkspaceRole(root)
	if role == "" {
		if _, found := files.ancestorWithMarker(root, manifestMarkers); found {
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

func (files *executionFiles) workspaceScopeForFile(fileName string) workspaceFileScope {
	if known, ok := files.scopes[fileName]; ok {
		return known
	}
	resolved := files.resolve(fileName)
	projectRoot, hasProject := files.findPackageRoot(parentDirectory(resolved))
	root, prefix := "", ""
	if hasProject {
		root = files.workspaceProjectRoot(projectRoot)
		prefix = files.workspacePackagePrefix(root)
	}
	scoped := baseName(resolved)
	if root != "" {
		scoped = rule.RelativePosix(root, resolved)
	}
	scopedPath := prefix + normalizeSlashes(scoped)
	pathKind := classifyTestPath(scopedPath, files.testDirectories)
	testKind := pathKind
	if pathKind != TestPathFixture && qualityWorkspaceRole.Test(prefix) {
		testKind = TestPathHelper
	}
	scope := workspaceFileScope{scopedPath: scopedPath, testKind: testKind}
	files.scopes[fileName] = scope
	return scope
}

// WorkspaceScopedPath is the path of a file relative to its workspace package; `relativeToScan` is optional (nil).
func WorkspaceScopedPath(fileSystem vfs.FS, fileName string, relativeToScan func(file string) string) string {
	return executionFilesForFS(fileSystem, nil).workspaceScopedPath(fileName, relativeToScan)
}

// WorkspaceScopedPathOf is WorkspaceScopedPath for a rule with a context; see TestPathKindInProjectOf.
func WorkspaceScopedPathOf(context *rule.Context, fileName string, relativeToScan func(file string) string) string {
	return executionFilesOf(context).workspaceScopedPath(fileName, relativeToScan)
}

func (files *executionFiles) workspaceScopedPath(fileName string, relativeToScan func(file string) string) string {
	if relativeToScan != nil {
		if _, found := files.findPackageRoot(parentDirectory(files.resolve(fileName))); !found {
			return relativeToScan(fileName)
		}
	}
	return files.workspaceScopeForFile(fileName).scopedPath
}

// findPackageRoot is the nearest folder with a project marker, never crossing the temporary folder.
func (files *executionFiles) findPackageRoot(directory string) (string, bool) {
	return files.nearestPackageRoot(directory, nil)
}

func (files *executionFiles) nearestPackageRoot(directory string, roots *TestPathRoots) (string, bool) {
	if known, ok := files.packageRoots[directory]; ok {
		return known.root, known.found
	}
	compute := func() packageRootAnswer {
		if files.hasMarker(directory, projectMarkers) {
			return packageRootAnswer{root: directory, found: true}
		}
		if !files.isTempRoot(directory) {
			if parent := parentDirectory(directory); parent != directory {
				root, found := files.nearestPackageRoot(parent, roots)
				return packageRootAnswer{root: root, found: found}
			}
		}
		return packageRootAnswer{}
	}
	var answer packageRootAnswer
	if roots == nil {
		answer = compute()
	} else {
		answer = roots.answers.Get(directory, compute)
	}
	files.packageRoots[directory] = answer
	return answer.root, answer.found
}

func (files *executionFiles) collectOtherScriptFiles(command string, root string, found *jskit.Set[string]) {
	// Other commands can add flags, environment assignments or shell wrappers around the same entry.
	for _, token := range scriptTokenPattern.All(command) {
		captured, _ := token.Group(1)
		entry := assignmentPrefixPattern.Replace(captured, func(*jsre.Match) string { return "" })
		if scriptFilePattern.Test(entry) {
			found.Add(resolvePath(root, entry))
		}
	}
}

func (files *executionFiles) packageToolingEntries(root string, scripts *jskit.Map[string, string]) *jskit.Set[string] {
	entries := jskit.NewSet[string]()
	otherScriptFiles := jskit.NewSet[string]()
	scripts.Each(func(name string, command string) {
		if !operatorScriptPattern.Test(name) {
			files.collectOtherScriptFiles(command, root, otherScriptFiles)
			return
		}
		commandMatch := nodeScriptCommandPattern.Exec(command)
		if commandMatch == nil {
			return
		}
		captured, _ := commandMatch.Group(1)
		script := outerQuotesPattern.Replace(captured, func(*jsre.Match) string { return "" })
		if script == "" || !scriptExtensionPattern.Test(script) {
			return
		}
		absolute := resolvePath(root, script)
		relative := normalizeSlashes(rule.RelativePosix(root, absolute))
		if isOutsideRelative(relative) {
			return
		}
		entries.Add(absolute)
	})
	for _, file := range entries.Values() {
		if otherScriptFiles.Has(file) {
			entries.Delete(file)
		}
	}
	return entries
}

// IsPackageToolingEntry reports whether the file is an operator script entry of its package.
func IsPackageToolingEntry(fileSystem vfs.FS, file string) bool {
	files := executionFilesForFS(fileSystem, nil)
	absolute := files.resolve(file)
	root, found := files.findPackageRoot(parentDirectory(absolute))
	return found && files.packageProfileForRoot(root).toolingEntries.Has(absolute)
}

// packageProfileForRoot reads the manifest of a package; a missing or malformed one leaves the defaults, as the
// TypeScript's catch does.
func (files *executionFiles) packageProfileForRoot(root string) *packageProfile {
	if known, ok := files.profiles[root]; ok {
		return known
	}
	profile := &packageProfile{bins: jskit.NewSet[string](), toolingEntries: jskit.NewSet[string]()}
	files.profiles[root] = profile
	text, ok := system.ReadRawText(files.fileSystem, joinPath(root, "package.json"))
	if !ok {
		return profile
	}
	if manifest, isObject := manifestObject(strings.TrimPrefix(text, "\ufeff")); isObject {
		files.readManifest(root, manifest, profile)
	}
	return profile
}

func (files *executionFiles) readManifest(root string, manifest map[string]jsonRaw, profile *packageProfile) {
	main, hasMain := jsonString(manifest["main"])
	if string(manifest["private"]) == "true" && hasMain && privateMainPattern.Test(main) {
		entry := resolvePath(root, main)
		if !isOutsideRelative(normalizeSlashes(rule.RelativePosix(root, entry))) {
			dependencies := jskit.NewMap[string, string]()
			for _, field := range []string{"peerDependencies", "dependencies", "optionalDependencies"} {
				jsonObjectEntries(manifest[field]).Each(func(name string, version jsonRaw) {
					if versionText, isText := jsonString(version); isText {
						dependencies.Set(name, versionText)
					} else {
						dependencies.Set(name, string(version))
					}
				})
			}
			profile.privateEntry = &NodeEntry{File: entry, Dependencies: dependencies}
		}
	}
	for _, entry := range binEntries(manifest["bin"]) {
		profile.bins.Add(resolvePath(root, entry))
	}
	profile.hasBin = profile.bins.Len() > 0
	scripts := jskit.NewMap[string, string]()
	jsonObjectEntries(manifest["scripts"]).Each(func(name string, command jsonRaw) {
		if commandText, isText := jsonString(command); isText {
			scripts.Set(name, commandText)
		}
	})
	profile.toolingEntries = files.packageToolingEntries(root, scripts)
	dependencyNames := append(jsonObjectEntries(manifest["dependencies"]).Keys(), jsonObjectEntries(manifest["peerDependencies"]).Keys()...)
	profile.hasNext = jsonObjectEntries(manifest["devDependencies"]).Has("next")
	browserEntry, hasBrowserEntry := jsonString(manifest["browser"])
	profile.hasBrowserEntry = hasBrowserEntry && browserEntry != "" || jsonObjectEntries(manifest["browser"]).Len() > 0
	for _, name := range dependencyNames {
		profile.hasNext = profile.hasNext || name == "next"
		profile.hasServerDeps = profile.hasServerDeps || serverPackageDependency.Test(name)
		profile.hasUIDeps = profile.hasUIDeps || uiPackageDependency.Test(name)
		profile.hasPageRenderer = profile.hasPageRenderer || pageRendererPackage.Test(name)
	}
}

// PrivateNodeEntry is the private package's `main` entry of the file's package, or nil.
func PrivateNodeEntry(fileSystem vfs.FS, file string) *NodeEntry {
	files := executionFilesForFS(fileSystem, nil)
	root, found := files.findPackageRoot(parentDirectory(files.resolve(file)))
	if !found {
		return nil
	}
	return files.packageProfileForRoot(root).privateEntry
}

// PackageUsesNext reports whether the file's package depends on `next`.
func PackageUsesNext(fileSystem vfs.FS, file string) bool {
	files := executionFilesForFS(fileSystem, nil)
	root, found := files.findPackageRoot(parentDirectory(files.resolve(file)))
	return found && files.packageProfileForRoot(root).hasNext
}

func (files *executionFiles) isPackageBinEntry(fileName string, profile *packageProfile) bool {
	if profile == nil || !profile.hasBin {
		return false
	}
	resolved := files.resolve(fileName)
	if profile.bins.Has(resolved) {
		return true
	}
	// Compiled .js bin entries correspond to .ts sources in the same location.
	asJs := typeScriptTailPattern.Replace(resolved, func(*jsre.Match) string { return ".js" })
	return asJs != resolved && profile.bins.Has(asJs)
}

func importSpecifiers(sourceFile *ast.SourceFile) []string {
	var specifiers []string
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if statement.Kind != ast.KindImportDeclaration {
			continue
		}
		declaration := statement.AsImportDeclaration()
		if declaration.ImportClause != nil && declaration.ImportClause.IsTypeOnly() {
			continue
		}
		if specifier := tsx.Unreparse(declaration.ModuleSpecifier); specifier != nil && specifier.Kind == ast.KindStringLiteral {
			specifiers = append(specifiers, specifier.Text())
		}
	}
	return specifiers
}

// HasUseClientDirective reports whether the file starts with a 'use client' directive.
func HasUseClientDirective(sourceFile *ast.SourceFile) bool {
	return hasDirective(sourceFile, "use client")
}

// HasUseServerDirective reports whether the file declares server actions.
func HasUseServerDirective(sourceFile *ast.SourceFile) bool {
	return hasDirective(sourceFile, "use server")
}

func hasDirective(sourceFile *ast.SourceFile, directive string) bool {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if statement.Kind != ast.KindExpressionStatement {
			return false
		}
		expression := tsx.Unreparse(statement.Expression())
		if expression.Kind != ast.KindStringLiteral {
			return false
		}
		if expression.Text() == directive {
			return true
		}
	}
	return false
}

// Both engines receive the compiler options parsed by bundled TypeScript.
func isNodeModuleKind(kind core.ModuleKind) bool {
	switch kind {
	case core.ModuleKindCommonJS, core.ModuleKindNode16, core.ModuleKindNode18, core.ModuleKindNode20, core.ModuleKindNodeNext:
		return true
	}
	return false
}

func isNodeResolution(kind core.ModuleResolutionKind) bool {
	switch kind {
	case core.ModuleResolutionKindNode10, core.ModuleResolutionKindNode16, core.ModuleResolutionKindNodeNext:
		return true
	}
	return false
}

// hasDomOnlyTsconfig takes the program's compiler options; nil stands for the TS `program` being undefined.
func hasDomOnlyTsconfig(options *core.CompilerOptions, profile *packageProfile) bool {
	if options == nil || (profile != nil && profile.hasServerDeps) {
		return false
	}
	hasDomLib := false
	for _, entry := range options.Lib {
		lowered := jskit.ToLowerCase(entry)
		if lowered == "dom" || strings.HasPrefix(lowered, "dom.") || strings.Contains(lowered, "lib.dom") {
			hasDomLib = true
			break
		}
	}
	if !hasDomLib {
		return false
	}
	// Node module/resolution targets run on Node even when `dom` is included for global fetch/URL.
	if isNodeModuleKind(options.Module) || isNodeResolution(options.ModuleResolution) {
		return false
	}
	// Omitted `types` lets TypeScript auto-include @types/node; only an explicit types list excluding
	// `node` (and not merely a test-runner global like vitest/globals) indicates a DOM-only project.
	if len(options.Types) == 0 {
		return false
	}
	for _, entry := range options.Types {
		lowered := jskit.ToLowerCase(entry)
		if lowered == "node" || strings.Contains(lowered, "vitest") || strings.Contains(lowered, "jest") {
			return false
		}
	}
	return true
}

// IsGeneratedPath reports whether the path names a generated file.
func IsGeneratedPath(fileName string) bool {
	return generatedNamePattern.Test(normalizeSlashes(fileName))
}

// IsVendoredMinified reports whether the path names a vendored or minified file.
func IsVendoredMinified(fileName string) bool {
	return vendoredMinifiedPattern.Test(normalizeSlashes(fileName))
}

// firstLine is `text.split(/\r?\n/, 1)[0]`.
func firstLine(text string) string {
	end := strings.IndexByte(text, '\n')
	if end < 0 {
		return text
	}
	return strings.TrimSuffix(text[:end], "\r")
}

const cliManifestReason = "CLI-only package manifest"

func (files *executionFiles) classifyTestOrCli(
	sourceFile *ast.SourceFile,
	relative string,
	scope workspaceFileScope,
	profile *packageProfile,
) *ExecutionContext {
	if scope.testKind != TestPathNone {
		return &ExecutionContext{Runtime: RuntimeTestFixture, Reasons: []string{"test-fixture path or filename"}}
	}
	reasons := []string{}
	text := sourceFile.Text()
	if strings.HasPrefix(text, "#!") && nodeShebangPattern.Test(firstLine(text)) {
		reasons = append(reasons, "node shebang")
	}
	if files.isPackageBinEntry(sourceFile.FileName(), profile) {
		reasons = append(reasons, "package.json bin entry")
	}
	startsProcess := len(reasons) > 0
	if profile != nil && profile.hasBin && !profile.hasServerDeps {
		reasons = append(reasons, cliManifestReason)
	}
	if cliToolingPathPattern.Test(relative) || cliToolingPathPattern.Test(scope.scopedPath) ||
		createPackagePattern.Test(scope.scopedPath) {
		reasons = append(reasons, "cli/tooling path")
	}
	if len(reasons) == 0 {
		return nil
	}
	if !startsProcess {
		evidence := files.browserEvidenceOf(sourceFile, relative, profile)
		if evidence.reason != "" {
			return &ExecutionContext{Runtime: RuntimeBrowser, Reasons: []string{evidence.reason}}
		}
		// The manifest alone does not say which of its commands and browser modules this file belongs to.
		if len(reasons) == 1 && reasons[0] == cliManifestReason && profile.hasBrowserEntry && !evidence.usesProcess {
			return nil
		}
	}
	return &ExecutionContext{Runtime: RuntimeCLITooling, Reasons: reasons}
}

func classifyBrowserOrServer(
	sourceFile *ast.SourceFile,
	relative string,
	scoped string,
	profile *packageProfile,
	options *core.CompilerOptions,
) *ExecutionContext {
	normalized := normalizeSlashes(sourceFile.FileName())
	imports := importSpecifiers(sourceFile)
	if serverRoutePattern.Test(relative) || serverRoutePattern.Test(scoped) {
		return &ExecutionContext{Runtime: RuntimeNodeServer, Reasons: []string{"server route handler file"}}
	}
	reasons := []string{}
	if jsxExtensionPattern.Test(normalized) {
		reasons = append(reasons, ".tsx/.jsx extension")
	}
	if HasUseClientDirective(sourceFile) {
		reasons = append(reasons, "'use client' directive")
	}
	for _, specifier := range imports {
		if uiFrameworkImports.Has(specifier) {
			reasons = append(reasons, "UI framework import")
			break
		}
	}
	if browserPathPattern.Test(relative) || browserPathPattern.Test(scoped) {
		reasons = append(reasons, "browser path")
	}
	if profile != nil && profile.hasUIDeps && !profile.hasServerDeps && !profile.hasBin {
		reasons = append(reasons, "browser-only package manifest")
	}
	if len(reasons) > 0 {
		return &ExecutionContext{Runtime: RuntimeBrowser, Reasons: reasons}
	}
	for _, specifier := range imports {
		if strings.HasPrefix(specifier, "node:") || serverImports.Has(specifier) || strings.HasPrefix(specifier, "@nestjs/") {
			return &ExecutionContext{Runtime: RuntimeNodeServer, Reasons: []string{"node/server import"}}
		}
	}
	if hasDomOnlyTsconfig(options, profile) {
		return &ExecutionContext{Runtime: RuntimeBrowser, Reasons: []string{"DOM-only tsconfig lib"}}
	}
	return &ExecutionContext{Runtime: RuntimeUnknown, Reasons: []string{}}
}

// ClassifyExecutionContext classifies a TypeScript/JavaScript source file into its primary execution runtime so rules
// across all pillars can demote or skip findings that do not apply to that environment. `program` is optional (nil).
func ClassifyExecutionContext(fileSystem vfs.FS, sourceFile *ast.SourceFile, program *compiler.Program) *ExecutionContext {
	return executionFilesForFS(fileSystem, program).classifyExecutionContext(sourceFile, program)
}

// ClassifyExecutionContextOf is ClassifyExecutionContext for a rule with a context: the result is cached per file and
// the probes are shared by the files of the program, like the WeakMaps of the TypeScript.
func ClassifyExecutionContextOf(context *rule.Context, sourceFile *ast.SourceFile, program *compiler.Program) *ExecutionContext {
	return executionFilesOf(context).classifyExecutionContext(sourceFile, program)
}

func (files *executionFiles) classifyExecutionContext(sourceFile *ast.SourceFile, program *compiler.Program) *ExecutionContext {
	cacheIndex := 0
	var options *core.CompilerOptions
	if program != nil {
		cacheIndex = 1
		options = program.Options()
	}
	if existing, ok := files.contexts[cacheIndex][sourceFile]; ok {
		return existing
	}
	var profile *packageProfile
	if packageRoot, found := files.findPackageRoot(parentDirectory(files.resolve(sourceFile.FileName()))); found {
		profile = files.packageProfileForRoot(packageRoot)
	}
	scope := files.workspaceScopeForFile(sourceFile.FileName())
	relative := files.relativePathInProject(sourceFile.FileName())
	result := files.classifyTestOrCli(sourceFile, relative, scope, profile)
	if result == nil {
		result = classifyBrowserOrServer(sourceFile, relative, scope.scopedPath, profile, options)
	}
	files.contexts[cacheIndex][sourceFile] = result
	return result
}
