package analysismodule

import (
	"path/filepath"
	"runtime"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The parts of a package.json the entry-point search reads are read from the decoded JSON object (jsonObject) by key:
// name, private, main, module, browser, bin, exports, workspaces, scripts, dependencies, devDependencies and
// peerDependencies. nest-cli.json is read the same way: sourceRoot, root, entryFile and projects.

var (
	sourceExtensions = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}
	builtExtensions  = map[string][]string{
		".js":  {".ts", ".tsx"},
		".mjs": {".mts"},
		".cjs": {".cts"},
		".jsx": {".tsx"},
	}
	outputFolders     = jskit.NewSet("dist", "build", "lib", "out")
	commandSeparators = jsre.MustCompile(`[\s'"=]+`, "")
	commandPathWord   = jsre.MustCompile(`\.[cm]?[jt]sx?$`, "")
	routeFrameworks   = jsre.MustCompile(`^(?:nuxt|@remix-run\/.+|react-router|@react-router\/.+|@sveltejs\/kit|astro|gatsby)$`, "")
	outputVariant     = jsre.MustCompile(`^(esm|cjs|commonjs)$`, "")
)

// Files that tools, frameworks or people run directly, or that are discovered by folder or file
// name instead of an import.
var (
	conventionalFolder = jsre.MustCompile(`(?:^|\/)(?:__tests__|__mocks__|tests?|e2e|cypress|playwright|\.storybook|scripts?|bin|[\w-]*migrations?[\w-]*|seeds?|seeders?|prisma|pages|routes|examples?|docs|benchmarks?|fixtures)\/`, "i")
	staticAssetFolder  = jsre.MustCompile(`(?:^|\/)(?:public|static)\/`, "i")
	conventionalName   = jsre.MustCompile(`(?:[.-](?:config|entity|migration|subscriber|seed|seeder|stories|story|global-?setup)\.[cm]?[jt]sx?$|(?:^|\/)\.?[\w-]*rc\.[cm]?[jt]s$|(?:^|\/)\d{10}[\w-]*\.[jt]s$|(?:^|\/)(?:gulpfile|gruntfile|knexfile|main|middleware|instrumentation|global-?setup)\.[cm]?[jt]sx?$|(?:^|\/)(?:jest|vitest)\.(?:setup|global-?setup)|(?:^|\/)app\/(?:entry\.client|entry\.server|root|routes)\.[cm]?[jt]sx?$)`, "i")
	packageRootEntry   = jsre.MustCompile(`^(?:src\/)?(?:index|server|app|worker|cli|handler)\.[cm]?[jt]sx?$`, "")
	githubWorkflow     = jsre.MustCompile(`^\.github\/workflows\/[^/]+\.ya?ml$`, "")
	tsconfigName       = jsre.MustCompile(`^tsconfig(?:\..+)?\.json$`, "")
	htmlName           = jsre.MustCompile(`\.html$`, "i")
	mocharcName        = jsre.MustCompile(`\.mocharc\.`, "")
	globCharacters     = jsre.MustCompile(`[*?{]`, "")
	appFolder          = jsre.MustCompile(`(?:^|\/)app\/`, "")
	nextAppRoute       = jsre.MustCompile(`^(?:src\/)?app\/(?:(?:global-error|global-not-found|manifest|robots)|(?:[^_\/][^\/]*\/)*(?:page|route|layout|loading|error|not-found|forbidden|unauthorized|template|default|sitemap|(?:icon|apple-icon|opengraph-image|twitter-image)\d*))\.[jt]sx?$`, "")
	applicationLoader  = jsre.MustCompile(`^(?:src\/)?(?:(?:main|middleware|instrumentation)\.[cm]?[jt]sx?|(?:pages|routes)\/.+)$`, "")
	pnpmPackages       = jsre.MustCompile(`^packages:[ \t]*$`, "")
	pnpmLineBreak      = jsre.MustCompile(`\r?\n`, "")
	pnpmContinuation   = jsre.MustCompile(`^[ \t]`, "")
	pnpmEntry          = jsre.MustCompile(`^\s*-\s*['"]?([^'"#\s]+)['"]?`, "")
	declarationFile    = jsre.MustCompile(`\.d\.[cm]?ts$`, "")
)

const nestDefaultSourceRoot = "src"

// Only app/ entries and Jest or Vitest setup paths can depend on a directory.
// Setup paths always contain a dot in the matching segment.
func hasConventionalName(file string) bool {
	if slash := strings.LastIndexByte(file, '/'); slash > 0 {
		directory := file[:slash]
		if !strings.Contains(directory, ".") && !strings.EqualFold(nodepath.Posix.Basename(directory), "app") {
			file = file[slash+1:]
		}
	}
	return conventionalName.Test(file)
}

const conventionalNamesPerPart = 1024

// conventionalNames is hasConventionalName for every file, tested in parallel because the unused-module passes ask
// about nearly every source file on one thread.
func conventionalNames(files []string) map[string]bool {
	parts := make([][]bool, min(runtime.GOMAXPROCS(0), max(1, len(files)/conventionalNamesPerPart)))
	var wait parallel.Group
	for index := range parts {
		wait.Go(func() {
			part := files[len(files)*index/len(parts) : len(files)*(index+1)/len(parts)]
			parts[index] = make([]bool, len(part))
			for position, file := range part {
				parts[index][position] = hasConventionalName(file)
			}
		})
	}
	wait.Wait()
	names := make(map[string]bool, len(files))
	for index, part := range parts {
		for position, conventional := range part {
			names[files[len(files)*index/len(parts)+position]] = conventional
		}
	}
	return names
}

func isToolConfig(file string) bool {
	return (strings.Contains(file, ".config.") || strings.Contains(file, ".mocharc.")) &&
		(configFile.Test(file) || jsonConfigFile.Test(file))
}

// readFile is `ts.sys.readFile`: nil when the file cannot be read.
func readFile(fileSystem vfs.FS, absolute string) *string {
	text, readable := fileSystem.ReadFile(absolute)
	if !readable {
		return nil
	}
	return &text
}

// templateString is the text `${value}` gives for a decoded JSON value.
func templateString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case float64:
		return jskit.NumberToString(typed)
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case nil:
		return "null"
	case []any:
		items := make([]string, len(typed))
		for index, item := range typed {
			if item != nil {
				items[index] = templateString(item)
			}
		}
		return strings.Join(items, ",")
	}
	return "[object Object]"
}

// nullish is `value === undefined || value === null`.
func nullish(value any) bool {
	return value == nil
}

// valuesOf is `Object.values(value ?? {})` for the decoded values the callers pass.
func valuesOf(value any) []any {
	switch typed := value.(type) {
	case jsonObject:
		if typed == nil {
			return []any{}
		}
		return objectValues(typed)
	case []any:
		return typed
	}
	return []any{}
}

// valueOf is `object[key]`.
func valueOf(object jsonObject, key string) any {
	value, _ := object.Get(key)
	return value
}

// Words of shell commands that look like a file or a path, such as `node dist/main.js` or
// `--entryFile queue/worker`.
func commandPaths(commands []string) []string {
	words := []string{}
	for _, command := range commands {
		for _, word := range commandSeparators.Split(command) {
			if commandPathWord.Test(word) || strings.Contains(word, "/") {
				words = append(words, word)
			}
		}
	}
	return words
}

func packageEntryPaths(manifest jsonObject) []string {
	scriptTokens := commandPaths(stringValues(valueOf(manifest, "scripts")))
	paths := stringValues([]any{
		valueOf(manifest, "main"),
		valueOf(manifest, "module"),
		valueOf(manifest, "browser"),
		valueOf(manifest, "bin"),
		valueOf(manifest, "exports"),
	})
	return append(paths, scriptTokens...)
}

func nestEntryPaths(config jsonObject) []string {
	projects := []jsonObject{}
	if projectsObject, isObject := asJSONObject(valueOf(config, "projects")); isObject {
		for _, project := range objectValues(projectsObject) {
			object, _ := asJSONObject(project)
			if object == nil {
				object = &collections.OrderedMap[string, any]{}
			}
			projects = append(projects, object)
		}
	}
	paths := []string{}
	for index, project := range append([]jsonObject{config}, projects...) {
		sourceRoot := valueOf(project, "sourceRoot")
		if nullish(sourceRoot) && index != 0 {
			sourceRoot = valueOf(project, "root")
		}
		if nullish(sourceRoot) {
			sourceRoot = valueOf(config, "sourceRoot")
		}
		if nullish(sourceRoot) {
			sourceRoot = nestDefaultSourceRoot
		}
		entryFile := valueOf(project, "entryFile")
		if nullish(entryFile) {
			entryFile = "main"
		}
		paths = append(paths, templateString(sourceRoot)+"/"+templateString(entryFile))
	}
	return paths
}

// Node substitutes the same captured subpath for every star on the right side of an exports map.
func exportTargetMatcher(pattern string) func(stem string) bool {
	parts := strings.Split(pattern, "*")
	stars := len(parts) - 1
	literalLength := jskit.Length(pattern) - stars
	return func(stem string) bool {
		lastPart := parts[len(parts)-1]
		// With no star the width is NaN or infinite in JavaScript, which is never an integer.
		// The byte comparisons rule out almost every file before the length is counted.
		if stars == 0 || !strings.HasPrefix(stem, parts[0]) || !strings.HasSuffix(stem, lastPart) {
			return false
		}
		span := jskit.Length(stem) - literalLength
		if span < 0 || span%stars != 0 {
			return false
		}
		if stars == 1 {
			return true
		}
		width := span / stars
		capture := jskit.Slice(stem, jskit.Length(parts[0]), jskit.Length(parts[0])+width)
		return strings.Join(parts, capture) == stem
	}
}

func entryStems(stem string) []string {
	segments := strings.Split(stem, "/")
	first, rest := segments[0], segments[1:]
	candidates := []string{stem, "src/" + stem}
	if !outputFolders.Has(first) {
		return candidates
	}
	outputs := []string{strings.Join(rest, "/")}
	if len(rest) > 1 && outputVariant.Test(rest[0]) {
		outputs = append(outputs, strings.Join(rest[1:], "/"))
	}
	for _, output := range outputs {
		candidates = append(candidates, "src/"+output, "lib/"+output)
		// A bare star at the root would mark every nested file as public.
		if !strings.HasPrefix(output, "*") {
			candidates = append(candidates, output)
		}
	}
	return candidates
}

func addWildcardEntry(directory string, entry string, known *jskit.Set[string], explicit map[string]bool) {
	relative := nodepath.Posix.Normalize(system.NormalizeSlashes(entry))
	pattern := relative
	for _, candidate := range sourceExtensions {
		if strings.HasSuffix(relative, candidate) {
			pattern = relative[:len(relative)-len(candidate)]
			break
		}
	}
	stems := entryStems(pattern)
	matches := make([]func(stem string) bool, len(stems))
	for index, candidate := range stems {
		matches[index] = exportTargetMatcher(nodepath.Posix.Join(directory, candidate))
	}
	for _, file := range known.Values() {
		// slice(0, -0) is the empty string, which is what a file with no extension gets.
		extensionLength := len(nodepath.Posix.Extname(file))
		stem := ""
		if extensionLength > 0 {
			stem = file[:len(file)-extensionLength]
		}
		for _, match := range matches {
			if match(stem) {
				explicit[file] = true
				break
			}
		}
	}
}

// parseScript returns nil when the file cannot be read. The script kind comes from the file name, TypeScript when it
// has no known extension, as createSourceFile does.
func parseScript(fileSystem vfs.FS, absolute string) *ast.SourceFile {
	text := readFile(fileSystem, absolute)
	if text == nil {
		return nil
	}
	return createSourceFile(absolute, *text)
}

// createSourceFile is `ts.createSourceFile(fileName, text, ts.ScriptTarget.Latest, true)`.
func createSourceFile(fileName string, text string) *ast.SourceFile {
	scriptKind := core.GetScriptKindFromFileName(fileName)
	if scriptKind == core.ScriptKindUnknown {
		scriptKind = core.ScriptKindTS
	}
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: tspath.Path(fileName)}, text, scriptKind)
}

func literalStrings(expression *ast.Node) []string {
	if ast.IsStringLiteralLike(expression) {
		return []string{expression.Text()}
	}
	if !ast.IsArrayLiteralExpression(expression) {
		return []string{}
	}
	values := []string{}
	for _, element := range expression.Elements() {
		if !ast.IsStringLiteralLike(element) {
			return []string{}
		}
		values = append(values, element.Text())
	}
	return values
}

// `schema: './db/*.table.ts'` (a string, array or glob) in a drizzle config names files drizzle-kit
// loads.
func drizzleSchemaPaths(sourceFile *ast.SourceFile) []string {
	paths := []string{}
	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		if !ast.IsPropertyAssignment(node) || !ast.IsIdentifier(node.Name()) || node.Name().Text() != "schema" {
			return
		}
		paths = append(paths, literalStrings(outerExpression(node.Initializer()))...)
	})
	return paths
}

var workingDirectoryCalls = jsre.MustCompile(`^(?:process\.cwd\(\)|__dirname|import\.meta\.dirname)$`, "")

// `.sequelizerc` names the config, models, seeders and migrations with
// path.resolve('src/db/config.cjs'), relative to the folder sequelize-cli runs in.
func sequelizePaths(sourceFile *ast.SourceFile) []string {
	paths := []string{}
	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(node.Expression()) {
			return
		}
		method := node.Expression().Name().Text()
		if method != "resolve" && method != "join" {
			return
		}
		parts := []*ast.Node{}
		for _, argument := range tsx.Arguments(node) {
			if !workingDirectoryCalls.Test(tsx.Text(sourceFile, argument)) {
				parts = append(parts, argument)
			}
		}
		if len(parts) == 0 {
			return
		}
		texts := make([]string, len(parts))
		for index, part := range parts {
			if !ast.IsStringLiteralLike(part) {
				return
			}
			texts[index] = part.Text()
		}
		paths = append(paths, nodepath.Posix.Join(texts...))
	})
	return paths
}

// Tools such as mocha expand `[abc]` classes in the paths they read, unlike loadwise's own config.
var toolGlobOptions = system.GlobOptions{CharacterClasses: true}

// A bracketed path such as `src/app/[locale]/**/*.spec.ts` may name a real Next.js-style folder, which the class
// reading never matches, so a bracketed glob also matches with its brackets taken literally.
func toolGlobExpressions(pattern string) []*system.GlobPattern {
	classReading := system.GlobExpression(pattern, toolGlobOptions)
	if strings.Contains(pattern, "[") {
		return []*system.GlobPattern{classReading, system.GlobExpression(pattern)}
	}
	return []*system.GlobPattern{classReading}
}

func anyGlobMatches(patterns []*system.GlobPattern, file string) bool {
	for _, pattern := range patterns {
		if pattern.Test(file) {
			return true
		}
	}
	return false
}

// existsSync is `fs.existsSync(target)`.
func existsSync(fileSystem vfs.FS, target string) bool {
	return fileSystem.FileExists(target) || fileSystem.DirectoryExists(target)
}

// Folders from the scan root up to the first one holding package.json or .git, where tool configs
// usually live.
func configFolders(fileSystem vfs.FS, root string) []string {
	folders := []string{}
	for folder := platformResolve(root); ; folder = platformDirname(folder) {
		folders = append(folders, folder)
		boundary := existsSync(fileSystem, platformJoin(folder, "package.json")) || existsSync(fileSystem, platformJoin(folder, ".git"))
		if boundary || platformDirname(folder) == folder {
			return folders
		}
	}
}

var (
	sourceFilePattern = jsre.MustCompile(`\.[cm]?[jt]sx?$`, "")
	skippedFolders    = jskit.NewSet("node_modules", "dist", "build", "out", "coverage")
)

// folderEntries is the `fs.Dirent` list of a folder, split into the directories and the regular files. A symbolic
// link is neither, as for a Dirent.
type folderEntries struct {
	directories []string
	files       []string
}

func readFolder(fileSystem vfs.FS, folder string) folderEntries {
	entries := fileSystem.GetAccessibleEntries(folder)
	if len(entries.Directories) == 0 && len(entries.Files) == 0 {
		noteUnlistedFolder(fileSystem, folder)
	}
	listed := folderEntries{directories: []string{}, files: []string{}}
	for _, name := range entries.Directories {
		if _, isLink := entries.Symlinks[name]; !isLink {
			listed.directories = append(listed.directories, name)
		}
	}
	for _, name := range entries.Files {
		if _, isLink := entries.Symlinks[name]; !isLink {
			listed.files = append(listed.files, name)
		}
	}
	return listed
}

// noteUnlistedFolder says so when an empty listing is a failed one: the folder may hold files that use an export.
func noteUnlistedFolder(fileSystem vfs.FS, folder string) {
	program := rule.ProgramOfFS(fileSystem)
	if program == nil {
		return
	}
	if code := system.ListingFailure(fileSystem, folder); code != "" {
		coveragenotes.NoteUnreadable(program, coveragenotes.UnreadableNote{
			Code: code, Location: filepath.FromSlash(folder), Consequence: "skipped it when looking for entry points",
		})
	}
}

func sourceFilesBelow(fileSystem vfs.FS, folder string) []string {
	files := []string{}
	pending := []string{folder}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		listed := readFolder(fileSystem, current)
		for _, name := range listed.directories {
			if strings.HasPrefix(name, ".") || skippedFolders.Has(name) {
				continue
			}
			pending = append(pending, platformJoin(current, name))
		}
		for _, name := range listed.files {
			if strings.HasPrefix(name, ".") {
				continue
			}
			if (sourceFilePattern.Test(name) && !declarationFile.Test(name)) || sharedmisc.IsImporterFile(name) {
				files = append(files, platformJoin(current, name))
			}
		}
	}
	return files
}

// workspaceGlobs returns ok=false for undefined.
func workspaceGlobs(fileSystem vfs.FS, folder string) ([]string, bool) {
	workspaces := valueOf(readConfig(fileSystem, folder, "package.json"), "workspaces")
	declared := workspaces
	if record, isRecord := asJSONObject(workspaces); isRecord {
		declared = valueOf(record, "packages")
	}
	if list, isList := declared.([]any); isList {
		globs := []string{}
		for _, glob := range list {
			if text, isText := glob.(string); isText {
				globs = append(globs, text)
			}
		}
		return globs, true
	}
	pnpm := readFile(fileSystem, platformJoin(folder, "pnpm-workspace.yaml"))
	if pnpm == nil || *pnpm == "" {
		return nil, false
	}
	lines := pnpmLineBreak.Split(*pnpm)
	start := -1
	for index, line := range lines {
		if pnpmPackages.Test(line) {
			start = index
			break
		}
	}
	if start < 0 {
		return nil, false
	}
	globs := []string{}
	for index := start + 1; index < len(lines); index++ {
		line := lines[index]
		if jskit.Trim(line) != "" && !pnpmContinuation.Test(line) {
			break
		}
		if match := pnpmEntry.Exec(line); match != nil {
			glob, _ := match.Group(1)
			globs = append(globs, glob)
		}
	}
	return globs, len(globs) > 0
}

// memberRule is one workspace glob: `include` is false for a `!` negation.
type memberRule struct {
	include bool
	pattern *system.GlobPattern
}

// includedByLastMatch applies the globs in order: the last one matching a folder decides.
func includedByLastMatch(rules []memberRule, child string) bool {
	for index := len(rules) - 1; index >= 0; index-- {
		if rules[index].pattern.Test(child) {
			return rules[index].include
		}
	}
	return false
}

// Member globs are shallow (apps/*, packages/**), so a bounded walk of folders is enough.
func matchingMemberFolders(fileSystem vfs.FS, folder string, globs []string) []string {
	rules := make([]memberRule, len(globs))
	for index, glob := range globs {
		rules[index] = memberRule{
			include: !strings.HasPrefix(glob, "!"),
			pattern: system.GlobExpression(strings.TrimSuffix(strings.TrimPrefix(glob, "!"), "/"), toolGlobOptions),
		}
	}
	members := []string{}
	pending := []string{""}
	for len(pending) > 0 {
		relative := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if len(strings.Split(relative, "/")) > 3 {
			continue
		}
		for _, name := range readFolder(fileSystem, platformJoin(folder, relative)).directories {
			if strings.HasPrefix(name, ".") || skippedFolders.Has(name) {
				continue
			}
			child := name
			if relative != "" {
				child = relative + "/" + name
			}
			if includedByLastMatch(rules, child) {
				members = append(members, platformJoin(folder, child))
			}
			pending = append(pending, child)
		}
	}
	return members
}

// The ancestor monorepo that lists the scanned package as a member, with its other member folders.
func siblingWorkspaces(fileSystem vfs.FS, packageFolder string) []string {
	for folder := platformDirname(packageFolder); platformDirname(folder) != folder; folder = platformDirname(folder) {
		globs, declared := workspaceGlobs(fileSystem, folder)
		if !declared {
			if existsSync(fileSystem, platformJoin(folder, ".git")) {
				return []string{}
			}
			continue
		}
		members := matchingMemberFolders(fileSystem, folder, globs)
		scanned := platformResolve(packageFolder)
		listed := false
		for _, member := range members {
			if member == scanned {
				listed = true
				break
			}
		}
		if !listed {
			return []string{}
		}
		siblings := []string{}
		for _, member := range members {
			if member != scanned {
				siblings = append(siblings, member)
			}
		}
		return siblings
	}
	return []string{}
}

// recordedRuntimeFolders is what the analysis already read from a file; false when it has to be read here.
func recordedRuntimeFolders(fileFacts *jskit.Map[string, model.SourceFacts], file string) ([]string, bool) {
	if fileFacts == nil {
		return nil, false
	}
	facts, hasFacts := fileFacts.Get(file)
	return facts.RuntimeFolders, hasFacts
}

// Folders that source code reads from by a computed file name or serves statically.
func collectRuntimeFolders(fileSystem vfs.FS, known *jskit.Set[string], root string, fileFacts *jskit.Map[string, model.SourceFacts]) *jskit.Set[string] {
	runtimeFolders := jskit.NewSet[string]()
	for _, file := range known.Values() {
		if folders, hasFacts := recordedRuntimeFolders(fileFacts, file); hasFacts {
			for _, folder := range folders {
				runtimeFolders.Add(folder)
			}
			continue
		}
		size, _ := fileSizeOf(fileSystem, platformJoin(root, file))
		if size == 0 || size > maintanalysis.MaxConsumerBytes {
			continue
		}
		text := ""
		if contents := readFile(fileSystem, platformJoin(root, file)); contents != nil {
			text = *contents
		}
		for _, folder := range maintanalysis.RuntimeDirectories(text).Values() {
			runtimeFolders.Add(folder)
		}
	}
	return runtimeFolders
}

// Deep imports such as `@acme/lib/client/download` from sibling workspace members, as subpaths of
// the package with the names they import. A subpath imported several times keeps every name, and
// `all` once any import uses the module.
func siblingImports(fileSystem vfs.FS, packageName string, members []string) *jskit.Map[string, model.ImportedNames] {
	prefix := packageName + "/"
	imports := jskit.NewMap[string, model.ImportedNames]()
	for _, member := range members {
		for _, file := range sourceFilesBelow(fileSystem, member) {
			recordFileSiblingImports(fileSystem, imports, file, prefix)
		}
	}
	return imports
}

func recordFileSiblingImports(fileSystem vfs.FS, imports *jskit.Map[string, model.ImportedNames], file string, prefix string) {
	if size, _ := fileSizeOf(fileSystem, file); size > maintanalysis.MaxConsumerBytes {
		return
	}
	text := readFile(fileSystem, file)
	if text == nil || !strings.Contains(*text, prefix) {
		return
	}
	source := createSourceFile(file, *text)
	if sharedmisc.IsImporterFile(file) {
		if source = parseComponent(fileSystem, file); source == nil {
			return
		}
	}
	unresolvedOnly := model.ModuleResolver{Resolve: func(string, string, *ast.Node, func(model.UnscannedLocation)) (string, bool) {
		return "", false
	}}
	for _, unresolved := range collectModuleUsage(source, file, unresolvedOnly).Unresolved {
		if strings.HasPrefix(unresolved.Specifier, prefix) {
			recordSiblingImport(imports, unresolved.Specifier[len(prefix):], unresolved.Names)
		}
	}
}

func recordSiblingImport(imports *jskit.Map[string, model.ImportedNames], subpath string, names model.ImportedNames) {
	known, hasKnown := imports.Get(subpath)
	if (hasKnown && known.All) || names.All {
		imports.Set(subpath, model.ImportedNames{All: true})
		return
	}
	merged := jskit.NewSet[string]()
	for _, name := range known.Names {
		merged.Add(name)
	}
	for _, name := range names.Names {
		merged.Add(name)
	}
	imports.Set(subpath, model.ImportedNames{Names: merged.Values()})
}

// An entry that an ancestor package.json declares relative to its own folder, such as
// `./dist/api/*.js`, as the path it takes from the scanned folder. The scanned `src` is what builds
// into that output folder. ok is false for undefined.
func entryBelowScanRoot(entry string, ancestorFolder string, root string) (string, bool) {
	relative := nodepath.Posix.Normalize(system.NormalizeSlashes(entry))
	scannedPrefix := system.NormalizeSlashes(platformRelative(ancestorFolder, root)) + "/"
	if strings.HasPrefix(relative, scannedPrefix) {
		return relative[len(scannedPrefix):], true
	}
	segments := strings.Split(relative, "/")
	if outputFolders.Has(segments[0]) {
		return strings.Join(segments[1:], "/"), true
	}
	return "", false
}

// A private package that declares none of these is an application rather than a library.
var packageEntryKeys = []string{"main", "module", "browser", "bin", "exports", "types", "typings", "typesVersions"}

// exportTarget is what a package publishes under one subpath of its name.
type exportTarget struct {
	subpath string
	value   any
}

// exportTargets reads the `exports` subpaths of a manifest, or the single entry `main` or `module` names.
func exportTargets(manifest jsonObject) []exportTarget {
	exportsObject, exportsIsRecord := asJSONObject(valueOf(manifest, "exports"))
	if exportsIsRecord && hasSubpathKey(exportsObject) {
		targets := []exportTarget{}
		for _, key := range objectKeys(exportsObject) {
			targets = append(targets, exportTarget{key, valueOf(exportsObject, key)})
		}
		return targets
	}
	value := valueOf(manifest, "exports")
	for _, fallback := range []string{"main", "module"} {
		if !nullish(value) {
			break
		}
		value = valueOf(manifest, fallback)
	}
	return []exportTarget{{".", value}}
}

func hasSubpathKey(exportsObject jsonObject) bool {
	for _, key := range objectKeys(exportsObject) {
		if strings.HasPrefix(key, ".") {
			return true
		}
	}
	return false
}

func addFilesBelow(matches *jskit.Set[string], files []string, prefix string) {
	for _, file := range files {
		if strings.HasPrefix(file, prefix) {
			matches.Add(file)
		}
	}
}

// directStrings keeps the string elements of a JSON list, without looking into nested values.
func directStrings(values []any) []string {
	texts := []string{}
	for _, value := range values {
		if text, isText := value.(string); isText {
			texts = append(texts, text)
		}
	}
	return texts
}

func insideAny(file string, folders []string) bool {
	for _, folder := range folders {
		if maintanalysis.IsInside(file, folder) {
			return true
		}
	}
	return false
}

// entryPointInput is the project createEntryPoints reads.
type entryPointInput struct {
	fileSystem  vfs.FS
	root        string
	inventory   []string
	sourceFiles []string
	// fileFacts is asked once, after the configuration files are read, and may wait for the analysis until then.
	fileFacts func() *jskit.Map[string, model.SourceFacts]
	testPaths *analysis.TestPaths
	// answersThrough is the file system of the functions the owner asks later; nil keeps fileSystem.
	answersThrough vfs.FS
	// workers read the HTML pages, each through a file system of its own; without them the pages are read one by one.
	workers     int
	newWorkerFS func() vfs.FS
	configs     *configCache
}

// createEntryPoints: `inventory` is every project-relative file; `sourceFiles` the analysed ones. Configuration files
// are read from disk.
// `fileFacts` holds what the scan already learned from each analysed file, so those files are not
// read again; it is nil when the TS passes undefined.
// OperatorScripts stays empty: the caller reads the documents beside the source analysis.
func createEntryPoints(input entryPointInput) model.EntryPoints {
	fileSystem, root, inventory, sourceFiles := input.fileSystem, input.root, input.inventory, input.sourceFiles
	testPaths := input.testPaths
	known := jskit.NewSet(sourceFiles...)
	explicit := map[string]bool{}
	runtimeEntries := map[string]bool{}
	packageDirectories := map[string]bool{}
	packageFrameworks := map[string]*jskit.Set[string]{}
	privateApplications := map[string]bool{}
	workspaceEntries := jskit.NewMap[string, string]()
	workspacePackages := jskit.NewMap[string, string]()

	nearestPackage := func(file string) string {
		for directory := nodepath.Posix.Dirname(file); ; directory = nodepath.Posix.Dirname(directory) {
			if _, isPackage := packageDirectories[directory]; isPackage {
				return directory
			}
			if directory == "." {
				return "."
			}
		}
	}

	// The analysed files that a package entry such as `dist/main.js` or `queue/worker` can name.
	entryFiles := func(directory string, entry string) []string {
		if strings.Contains(entry, "*") {
			return []string{}
		}
		relative := nodepath.Posix.Normalize(system.NormalizeSlashes(entry))
		extension := nodepath.Posix.Extname(relative)
		stem := relative
		for _, candidate := range sourceExtensions {
			if candidate == extension {
				stem = relative[:len(relative)-len(extension)]
				break
			}
		}
		stems := entryStems(stem)
		extensions := append(append([]string{}, builtExtensions[extension]...), sourceExtensions...)
		candidates := []string{relative}
		for _, base := range stems {
			for _, candidateExtension := range extensions {
				candidates = append(candidates, base+candidateExtension, base+"/index"+candidateExtension)
			}
		}
		files := []string{}
		for _, candidate := range candidates {
			if file := nodepath.Posix.Join(directory, candidate); known.Has(file) {
				files = append(files, file)
			}
		}
		return files
	}

	addEntry := func(directory string, entry string) {
		for _, file := range entryFiles(directory, entry) {
			explicit[file] = true
		}
	}

	inventoryFiles := map[string]bool{}
	bazelTestFolders := map[string]bool{}
	testCafeFolders := map[string]bool{}
	emailFolders := map[string][]string{}
	emberApps := map[string]bool{}
	emberReferences := map[string]string{}
	eggModelFolders := map[string]bool{}
	for _, file := range inventory {
		inventoryFiles[file] = true
		if strings.HasSuffix(file, "_test.ts") {
			bazelTestFolders[nodepath.Posix.Dirname(file)] = true
		}
	}
	addDockerScriptEntries := func(directory string, scripts []any) {
		for _, value := range scripts {
			script, isText := value.(string)
			if !isText {
				continue
			}
			build, isBuild := localDockerBuild(script, directory)
			if !isBuild || !inventoryFiles[build.dockerfile] {
				continue
			}
			entry, hasEntry := dockerNodeEntry(readFile(fileSystem, platformJoin(root, build.dockerfile)), build.contextDirectory, known)
			if hasEntry && entry != "" {
				explicit[entry] = true
			}
		}
	}

	var addConfigPaths func(directory string, entries []string, loadsFolder bool)

	addManifest := func(directory string, file string) {
		manifest := input.configs.read(fileSystem, root, file)
		hasEntryKey := false
		for _, key := range packageEntryKeys {
			if manifest.Has(key) {
				hasEntryKey = true
				break
			}
		}
		if valueOf(manifest, "private") == true && !hasEntryKey {
			privateApplications[directory] = true
		}
		dependencyNames := collections.OrderedMap[string, any]{}
		for _, section := range []string{"dependencies", "devDependencies", "peerDependencies"} {
			if object, isObject := asJSONObject(valueOf(manifest, section)); isObject {
				for _, name := range objectKeys(object) {
					dependencyNames.Set(name, nil)
				}
			}
		}
		dependencies := objectKeys(&dependencyNames)
		if name, isText := valueOf(manifest, "name").(string); isText && directory != "." {
			workspacePackages.Set(name, directory)
			for _, target := range exportTargets(manifest) {
				if target.subpath != "." && !strings.HasPrefix(target.subpath, "./") {
					continue
				}
				matches := jskit.NewSet[string]()
				for _, entry := range stringValues(target.value) {
					addFilesBelow(matches, entryFiles(directory, entry), directory+"/")
				}
				if matches.Len() == 1 {
					workspaceEntries.Set(name+target.subpath[1:], matches.Values()[0])
				}
			}
		}
		routed := false
		for _, dependency := range dependencies {
			if routeFrameworks.Test(dependency) {
				routed = true
				break
			}
		}
		packageDirectories[directory] = routed
		packageFrameworks[directory] = conventionFrameworks(dependencies)
		routes := nodepath.Posix.Join(directory, "app/routes.ts")
		if dependencyNames.Has("@react-router/dev") && inventoryFiles[routes] {
			source := createSourceFile(platformJoin(root, routes), readSmallFile(fileSystem, root, routes))
			if pages, complete := reactRouterPages(source); complete {
				packageDirectories[directory] = false
				for _, page := range pages {
					addEntry(directory, "app/"+page)
				}
			}
		}
		if dependencyNames.Has("thinkjs") {
			addThinkEntries(fileSystem, root, directory, known, explicit)
		}
		if dependencyNames.Has("ember-source") && dependencyNames.Has("ember-cli") {
			emberApps[directory] = true
		}
		if dependencyNames.Has("egg") && dependencyNames.Has("egg-mongoose") {
			plugin := nodepath.Posix.Join(directory, "config/plugin.js")
			if inventoryFiles[plugin] && eggMongooseEnabled(fileSystem, root, plugin) {
				eggModelFolders[nodepath.Posix.Join(directory, "app/model")] = true
			}
		}
		for _, entry := range packageEntryPaths(manifest) {
			addEntry(directory, entry)
		}
		if declaresDependency(manifest, "expo") {
			for _, entry := range expoPluginEntries(fileSystem, root, directory) {
				addEntry(directory, entry)
			}
		}
		scripts := valuesOf(valueOf(manifest, "scripts"))
		if dependencyNames.Has("react-email") {
			if folders := reactEmailFolders(directory, scripts); len(folders) != 0 {
				emailFolders[directory] = folders
			}
		}
		if dependencyNames.Has("testcafe") {
			for _, script := range scripts {
				if folder := testCafeDirectory(script, directory); folder != "" {
					testCafeFolders[folder] = true
				}
			}
		}
		if dependencyNames.Has("react-scripts") {
			if setup := reactScriptsTestSetup(directory, manifest, scripts, inventoryFiles); known.Has(setup) {
				explicit[setup] = true
			}
		}
		if dependencyNames.Has("webpack-dev-server") {
			for _, source := range webpackLauncherEntries(fileSystem, root, directory, scripts, known) {
				explicit[source] = true
			}
		}
		for _, file := range storybookConfigFiles(directory, scripts) {
			if known.Has(file) {
				explicit[file] = true
			}
		}
		addDockerScriptEntries(directory, scripts)
		// Mocha and Jest also read their options from package.json instead of a config file.
		for _, script := range scripts {
			if text, isText := script.(string); isText {
				addConfigPaths(directory, mochaScriptPaths(text), true)
			}
		}
		for _, toolKey := range []string{"mocha", "jest"} {
			toolOptions, isRecord := asJSONObject(valueOf(manifest, toolKey))
			if !isRecord {
				toolOptions = &collections.OrderedMap[string, any]{}
			}
			addConfigPaths(directory, jsonConfigFilePaths(toolOptions), toolKey == "mocha")
		}
		for _, entry := range stringValues(valueOf(manifest, "exports")) {
			if strings.Contains(entry, "*") {
				addWildcardEntry(directory, entry, known, explicit)
			}
		}
	}

	addKnownEntry := func(file string) {
		if known.Has(file) {
			explicit[file] = true
		}
	}

	// Electron Vite serves root-relative URLs from the renderer root for its HTML inputs.
	rendererRoots := map[string]string{}
	addHtmlScripts := func(file string, scripts []string) {
		for _, src := range scripts {
			base := nodepath.Posix.Dirname(file)
			if strings.HasPrefix(src, "/") {
				if renderer := rendererRoots[file]; renderer != "" {
					base = renderer
				} else {
					base = nearestPackage(file)
				}
			}
			addKnownEntry(nodepath.Posix.Join(base, nodepath.Posix.Normalize(src)))
		}
	}

	// Mocha loads every file in a folder named as a spec; other tools resolve a folder to its index,
	// so only mocha paths expand.
	addFolderFiles := func(directory string, entry string, excluded []*system.GlobPattern) {
		folder := strings.TrimSuffix(nodepath.Posix.Normalize(nodepath.Posix.Join(directory, system.NormalizeSlashes(entry))), "/")
		if folder == "." || system.IsParentRelative(folder) {
			return
		}
		for _, file := range known.Values() {
			if strings.HasPrefix(file, folder+"/") && !anyGlobMatches(excluded, file) {
				explicit[file] = true
			}
		}
	}

	addConfigPath := func(directory string, entry string, loadsFolder bool, excluded []*system.GlobPattern) {
		normalized := system.NormalizeSlashes(entry)
		if strings.HasPrefix(normalized, "!") {
			return
		}
		// A bracketed name may be a literal file or a glob class, so it gets both.
		literalFiles := entryFiles(directory, normalized)
		bracketed := strings.Contains(normalized, "[")
		if !globCharacters.Test(normalized) {
			for _, file := range literalFiles {
				if !anyGlobMatches(excluded, file) {
					explicit[file] = true
				}
			}
			extension := nodepath.Posix.Extname(normalized)
			isSourceExtension := false
			for _, candidate := range sourceExtensions {
				if candidate == extension {
					isSourceExtension = true
					break
				}
			}
			if loadsFolder && !isSourceExtension {
				addFolderFiles(directory, normalized, excluded)
			}
			// Mocha also expands the brackets as a glob, so a bracketed name keeps its glob matches too.
			if !bracketed {
				return
			}
		}
		patterns := toolGlobExpressions(nodepath.Posix.Normalize(nodepath.Posix.Join(directory, normalized)))
		for _, file := range known.Values() {
			if anyGlobMatches(patterns, file) && !anyGlobMatches(excluded, file) {
				explicit[file] = true
			}
		}
	}

	addConfigPaths = func(directory string, entries []string, loadsFolder bool) {
		excluded := []*system.GlobPattern{}
		for _, entry := range entries {
			normalized := system.NormalizeSlashes(entry)
			if strings.HasPrefix(normalized, "!") && len(normalized) > 1 {
				excluded = append(excluded, system.GlobExpression(nodepath.Posix.Normalize(nodepath.Posix.Join(directory, normalized[1:])), toolGlobOptions))
			}
		}
		for _, entry := range entries {
			addConfigPath(directory, entry, loadsFolder, excluded)
		}
	}

	addConfigFiles := func(file string, directory string) {
		var paths []string
		if jsonConfigFile.Test(file) {
			paths = jsonConfigFilePaths(input.configs.read(fileSystem, root, file))
		} else {
			absolute := platformJoin(root, file)
			sourceFile := parseScript(fileSystem, absolute)
			if sourceFile == nil {
				sourceFile = createSourceFile(absolute, "")
			}
			name := nodepath.Posix.Basename(file)
			electron := strings.HasPrefix(name, "electron.vite.config.")
			// These tools name exact files. Don't expand a sibling with the same stem or a glob.
			rendererPage := func(entry string) {
				normalized := nodepath.Posix.Normalize(system.NormalizeSlashes(entry))
				if strings.HasPrefix(normalized, "src/renderer/") && htmlName.Test(normalized) {
					rendererRoots[nodepath.Posix.Join(directory, normalized)] = nodepath.Posix.Join(directory, "src/renderer")
				}
			}
			for _, entry := range configuredSourcePaths(sourceFile, name, electron, rendererPage) {
				if !platformIsAbsolute(entry) {
					addKnownEntry(nodepath.Posix.Join(directory, system.NormalizeSlashes(entry)))
				}
			}
			if electron && usesDefaultPreload(sourceFile) {
				addKnownEntry(defaultPreload(directory, known.Has))
			}
			if !electron && !namedWebpackConfig(name) && name != "gulpfile.js" && !strings.HasPrefix(name, "tsdown.config.") {
				paths = configFilePaths(sourceFile)
			}
		}
		addConfigPaths(directory, paths, mocharcName.Test(file))
	}

	addEntries := func(directory string, entries []string) {
		for _, entry := range entries {
			addEntry(directory, entry)
		}
	}

	addSequelizeEntries := func(file string, directory string) {
		sourceFile := parseScript(fileSystem, platformJoin(root, file))
		entries := []string{}
		if sourceFile != nil {
			entries = sequelizePaths(sourceFile)
		}
		addEntries(directory, entries)
	}

	// Each file kind names its entry points in its own way; the first kind that matches wins.
	// A local base may have any filename. Respect the last-defined files list
	// and resolve it relative to the config that declares it.
	addConfigEntries := func(file string) {
		pending := []string{file}
		visited := map[string]bool{}
		for len(pending) > 0 {
			config := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			if config == "" {
				break
			}
			if visited[config] {
				continue
			}
			visited[config] = true
			options := readConfig(fileSystem, root, config)
			directory := nodepath.Posix.Dirname(config)
			if files, isList := valueOf(options, "files").([]any); isList {
				addEntries(directory, directStrings(files))
				return
			}
			parents := []any{valueOf(options, "extends")}
			if list, isList := valueOf(options, "extends").([]any); isList {
				parents = list
			}
			for _, value := range parents {
				parent, isText := value.(string)
				if !isText || !strings.HasPrefix(parent, ".") {
					continue
				}
				target := nodepath.Posix.Join(directory, system.NormalizeSlashes(parent))
				if inventoryFiles[target] {
					pending = append(pending, target)
				} else if inventoryFiles[target+".json"] {
					pending = append(pending, target+".json")
				}
			}
		}
	}

	var htmlPages []string
	addFileEntries := func(file string) {
		directory := nodepath.Posix.Dirname(file)
		name := nodepath.Posix.Basename(file)
		if name == "package.json" {
			addManifest(directory, file)
			return
		}
		if name == "application.js" && strings.HasSuffix("/"+directory, "/app/assets/javascripts") {
			manifest := nodepath.Posix.Join(directory, "../config/manifest.js")
			if inventoryFiles[manifest] {
				for _, script := range sprocketsScripts(fileSystem, root, manifest, file) {
					addKnownEntry(nodepath.Posix.Join(directory, script+".js"))
				}
			}
		}
		if len(emberApps) != 0 && strings.HasSuffix(name, ".hbs") {
			owner := nearestPackage(file)
			if emberApps[owner] && strings.HasPrefix(file, nodepath.Posix.Join(owner, "app/templates")+"/") {
				for _, component := range emberComponents(readSmallFile(fileSystem, root, file)) {
					emberReferences[nodepath.Posix.Join(owner, "app/components", component+".js")] = owner
				}
			}
		}
		if eggModelFolders[directory] && strings.HasSuffix(name, ".js") && known.Has(file) && eggModelFactory(fileSystem, root, file) {
			explicit[file] = true
		}
		if (name == "BUILD" || name == "BUILD.bazel") && bazelTestFolders[directory] {
			if name == "BUILD" && inventoryFiles[file+".bazel"] {
				return
			}
			for _, test := range bazelTestSources(readSmallFile(fileSystem, root, file)) {
				addKnownEntry(nodepath.Posix.Join(directory, test))
			}
			return
		}
		if testCafeFolders[directory] && known.Has(file) && registersTestCafeSuite(platformJoin(root, file), readSmallFile(fileSystem, root, file)) {
			explicit[file] = true
		}
		if name == "project.json" {
			addEntries(directory, commandPaths(stringValues(readConfig(fileSystem, root, file))))
			return
		}
		if dashboardManifest(name) {
			for _, entry := range dashboardPluginEntries(readConfig(fileSystem, root, file)) {
				addEntry(directory, entry)
			}
			return
		}
		if name == "nest-cli.json" {
			addEntries(directory, nestEntryPaths(readConfig(fileSystem, root, file)))
			return
		}
		if angularPackageConfig.Test(name) {
			// Only code of this repository uses a private library, so its unused exports are still unused.
			if !privateApplications[nearestPackage(file)] {
				addKnownEntry(nodepath.Posix.Join(directory, angularPackageEntry(readConfig(fileSystem, root, file))))
			}
			return
		}
		if docusaurusConfig.Test(name) {
			for _, module := range docusaurusModules(createSourceFile(platformJoin(root, file), readSmallFile(fileSystem, root, file))) {
				addKnownEntry(moduleFile(nodepath.Posix.Join(directory, module), known))
			}
			return
		}
		if linterPluginLists[name] != nil {
			for _, module := range linterPluginPaths(name, readConfig(fileSystem, root, file)) {
				addKnownEntry(moduleFile(nodepath.Posix.Join(directory, module), known))
			}
			return
		}
		if tsconfigName.Test(name) {
			addConfigEntries(file)
			return
		}
		if githubWorkflow.Test(file) {
			text := ""
			if contents := readFile(fileSystem, platformJoin(root, file)); contents != nil {
				text = *contents
			}
			for _, entry := range workflowNodeEntries(text) {
				addKnownEntry(entry)
			}
			return
		}
		if name == "gulpfile.js" || isToolConfig(file) {
			addConfigFiles(file, directory)
			return
		}
		switch name {
		case "prisma.config.ts", "prisma.config.mts", "prisma.config.js", "prisma.config.mjs":
			source := createSourceFile(platformJoin(root, file), readSmallFile(fileSystem, root, file))
			if entry := prismaContractPath(source); entry != "" {
				addKnownEntry(nodepath.Posix.Join(directory, entry))
			}
			return
		case "astro.config.mjs", "astro.config.js", "astro.config.ts":
			text := readSmallFile(fileSystem, root, file)
			if !strings.Contains(text, "@astrojs/starlight") {
				return
			}
			source := createSourceFile(platformJoin(root, file), text)
			for _, entry := range starlightEntries(source) {
				addKnownEntry(nodepath.Posix.Join(directory, entry))
			}
			return
		case "rsbuild.config.mjs", "rsbuild.config.js", "rsbuild.config.ts":
			manifest := nodepath.Posix.Join(directory, "manifest.webapp")
			if !inventoryFiles[manifest] {
				return
			}
			source := createSourceFile(platformJoin(root, file), readSmallFile(fileSystem, root, file))
			options := cozyTargetOptions(source)
			if options == nil {
				return
			}
			app := parseConfigObject(platformJoin(root, manifest), readSmallFile(fileSystem, root, manifest))
			for _, entry := range cozyManifestEntries(options, app) {
				addKnownEntry(nodepath.Posix.Join(directory, entry))
			}
			return
		}
		if htmlName.Test(name) {
			htmlPages = append(htmlPages, file)
			return
		}
		if name == ".spectral.yaml" || name == ".spectral.yml" {
			for _, entry := range spectralFunctions(readSmallFile(fileSystem, root, file)) {
				addKnownEntry(nodepath.Posix.Join(directory, entry))
			}
			return
		}
		if name == "runfile.toml" {
			for _, entry := range runfileDenoEntries(readSmallFile(fileSystem, root, file)) {
				addKnownEntry(nodepath.Posix.Join(directory, entry))
			}
			return
		}
		if stem, shell := strings.CutSuffix(name, ".sh"); shell {
			target, local := localScript(stem+".js", directory, known)
			if local && target == nodepath.Posix.Join(directory, stem+".js") &&
				mochaRunsSibling(readSmallFile(fileSystem, root, file), stem+".js") {
				explicit[target] = true
			}
			return
		}
		if mochaConfigYaml.Test(name) {
			text := ""
			if contents := readFile(fileSystem, platformJoin(root, file)); contents != nil {
				text = *contents
			}
			addConfigPaths(directory, mochaYamlPaths(text), true)
			return
		}
		if name == ".sequelizerc" {
			addSequelizeEntries(file, directory)
		}
	}
	// Root-relative script sources need their package even when index.html sorts before package.json.
	for _, file := range inventory {
		if nodepath.Posix.Basename(file) == "package.json" {
			addFileEntries(file)
		}
	}
	for _, file := range inventory {
		if nodepath.Posix.Basename(file) != "package.json" {
			addFileEntries(file)
		}
	}
	for index, scripts := range pageScripts(input, htmlPages) {
		addHtmlScripts(htmlPages[index], scripts)
	}

	var fileFacts *jskit.Map[string, model.SourceFacts]
	if input.fileFacts != nil {
		fileFacts = input.fileFacts()
	}
	// Folders that source code reads from by a computed file name or serves statically hold files
	// nothing imports.
	runtimeFolders := collectRuntimeFolders(fileSystem, known, root, fileFacts).Values()
	if len(runtimeFolders) > 0 {
		for _, file := range known.Values() {
			if insideAny(file, runtimeFolders) {
				runtimeEntries[file] = true
			}
		}
	}

	// Drizzle configs often sit above the scanned folder, at the package or repository root.
	addPathOrGlob := func(configFolder string, entry string) {
		relative := system.NormalizeSlashes(platformRelative(root, platformResolve(configFolder, entry)))
		if relative == "" || system.IsParentRelative(relative) || platformIsAbsolute(relative) {
			return
		}
		if globCharacters.Test(entry) {
			patterns := toolGlobExpressions(relative)
			for _, file := range known.Values() {
				if anyGlobMatches(patterns, file) {
					explicit[file] = true
				}
			}
			return
		}
		// A folder schema loads every file in it.
		addEntry(".", relative)
		for _, file := range known.Values() {
			if strings.HasPrefix(file, relative+"/") {
				explicit[file] = true
			}
		}
	}
	addDrizzleSchemas := func(folder string, name string) {
		for _, entry := range drizzleConfigSchemas(fileSystem, folder, name) {
			addPathOrGlob(folder, entry)
		}
	}
	// The inventory holds the configs of the scanned folder and the packages below it, but not the ones the scan
	// excludes. The default names are read from disk in the scanned folder and above it, where nothing is listed.
	for _, file := range inventory {
		directory, name := nodepath.Posix.Dirname(file), nodepath.Posix.Basename(file)
		if isDrizzleConfig(name) && (directory != "." || !isDefaultDrizzleConfig(name)) {
			addDrizzleSchemas(platformJoin(root, directory), name)
		}
	}
	for _, folder := range configFolders(fileSystem, root) {
		for _, name := range defaultDrizzleConfigs {
			addDrizzleSchemas(folder, name)
		}
	}

	// A package.json above the scanned folder lists the package's public entry points, which build
	// from this folder.
	addAncestorManifest := func(folder string) {
		manifest := readConfig(fileSystem, folder, "package.json")
		entries := stringValues([]any{
			valueOf(manifest, "main"),
			valueOf(manifest, "module"),
			valueOf(manifest, "browser"),
			valueOf(manifest, "bin"),
			valueOf(manifest, "exports"),
		})
		for _, entry := range entries {
			entryBelowRoot, isBelow := entryBelowScanRoot(entry, folder, root)
			if !isBelow {
				continue
			}
			if strings.Contains(entry, "*") {
				addWildcardEntry(".", entryBelowRoot, known, explicit)
			} else {
				addEntry(".", entryBelowRoot)
			}
		}
	}
	for _, folder := range configFolders(fileSystem, root)[1:] {
		if existsSync(fileSystem, platformJoin(folder, "package.json")) {
			addAncestorManifest(folder)
		}
	}

	// Another member of the same monorepo may deep-import this package by name, which no scanned file
	// shows.
	siblingUsages := []model.ModuleImport{}
	ownManifest := readConfig(fileSystem, root, "package.json")
	// A workspace can install Next at the root while each application owns its
	// config. Only treat route files in those packages as implicit entries.
	if declaresDependency(ownManifest, "next") {
		for directory, frameworks := range packageFrameworks {
			prefix := nodepath.Posix.Join(directory, "next.config.")
			if inventoryFiles[prefix+"js"] || inventoryFiles[prefix+"mjs"] || inventoryFiles[prefix+"ts"] {
				frameworks.Add("next")
			}
		}
	}
	if ownName, isText := valueOf(ownManifest, "name").(string); isText {
		imports := siblingImports(fileSystem, ownName, siblingWorkspaces(fileSystem, root))
		for _, subpath := range imports.Keys() {
			names, _ := imports.Get(subpath)
			for _, file := range entryFiles(".", subpath) {
				siblingUsages = append(siblingUsages, model.ModuleImport{To: file, Names: names})
			}
		}
	}

	packageRelative := func(file string) string {
		packageDirectory := nearestPackage(file)
		if packageDirectory == "." {
			return file
		}
		return file[len(packageDirectory)+1:]
	}

	if input.answersThrough != nil {
		// Everything read so far is read. The functions below read when the owner asks, and tell the owner.
		fileSystem = input.answersThrough
	}
	// Tests, scripts, configuration and migrations are run by tools, so what they load says nothing
	// about the application.
	// The unused-module passes ask about the same file as both an importer and
	// an entry point. Keep the answer local to this inventory and its packages.
	conventionalFolders := map[string]bool{}
	inConventionalFolder := func(file string) bool {
		// Folder conventions end in a slash, so sibling files share the result.
		folder := file[:strings.LastIndexByte(file, '/')+1]
		if matches, known := conventionalFolders[folder]; known {
			return matches
		}
		matches := conventionalFolder.Test(folder)
		conventionalFolders[folder] = matches
		return matches
	}
	executableTooling := make(map[string]bool, len(sourceFiles))
	sourceConventionalNames := conventionalNames(sourceFiles)
	isConventionalName := func(file string) bool {
		if conventional, known := sourceConventionalNames[file]; known {
			return conventional
		}
		return hasConventionalName(file)
	}
	isExecutableToolingFile := func(file string) bool {
		if tooling, known := executableTooling[file]; known {
			return tooling
		}
		// Files beside package.json are scripts run by hand, a Dockerfile or CI.
		tooling := testPaths.Kind(fileSystem, platformResolve(root, file), file) != sharedmisc.TestPathNone ||
			inConventionalFolder(file) ||
			isConventionalName(file) ||
			!strings.Contains(packageRelative(file), "/")
		executableTooling[file] = tooling
		return tooling
	}
	isToolingFile := func(file string) bool {
		if staticAssetFolder.Test(file) {
			return true
		}
		if !isExecutableToolingFile(file) {
			return false
		}
		// Application entry points can load code dynamically, unlike build scripts.
		return !applicationLoader.Test(packageRelative(file)) || isToolConfig(file) ||
			testPaths.Kind(fileSystem, platformResolve(root, file), file) != sharedmisc.TestPathNone
	}

	// A file holding only comments, kept on purpose so that a build or tool finds the path it
	// expects.
	placeholders := map[string]bool{}
	isPlaceholder := func(file string) bool {
		if fileFacts != nil {
			if facts, hasFacts := fileFacts.Get(file); hasFacts {
				return facts.Placeholder
			}
		}
		if cached, isCached := placeholders[file]; isCached {
			return cached
		}
		var sourceFile *ast.SourceFile
		// An absent file has no size, which reads as infinitely large.
		if size, sized := fileSizeOf(fileSystem, platformJoin(root, file)); sized && size <= maintanalysis.PlaceholderMaxBytes {
			sourceFile = parseScript(fileSystem, platformJoin(root, file))
		}
		placeholder := sourceFile != nil && len(tsx.Statements(sourceFile.AsNode())) == 0
		placeholders[file] = placeholder
		return placeholder
	}

	// Frameworks consume specific exports. Preserve the usual entry-point
	// treatment if another tool also loads the file.
	var frameworkExports map[string][]string
	for _, file := range sourceFiles {
		nextRoute := strings.HasSuffix(file, "/route.ts") || strings.HasSuffix(file, "/route.js")
		if !nextRoute && len(emberReferences) == 0 && len(emailFolders) == 0 {
			continue
		}
		if explicit[file] || runtimeEntries[file] {
			continue
		}
		emberOwner, referenced := emberReferences[file]
		if (referenced && emberOwner == nearestPackage(file) && isEmberComponent(input.fileSystem, root, file)) ||
			(len(emailFolders) != 0 && (strings.HasSuffix(file, ".tsx") || strings.HasSuffix(file, ".jsx")) &&
				isReactEmailPreview(input.fileSystem, root, file, emailFolders[nearestPackage(file)])) {
			if frameworkExports == nil {
				frameworkExports = make(map[string][]string)
			}
			explicit[file] = true
			frameworkExports[file] = []string{"default"}
			continue
		}
		if !nextRoute || !appFolder.Test(file) {
			continue
		}
		frameworks := packageFrameworks[nearestPackage(file)]
		if frameworks != nil && frameworks.Has("next") && nextAppRoute.Test(packageRelative(file)) && !isExecutableToolingFile(file) {
			if frameworkExports == nil {
				frameworkExports = make(map[string][]string)
			}
			frameworkExports[file] = nextHandlerExports
		}
	}

	isExecutableEntryPoint := func(file string) bool {
		if explicit[file] ||
			isPlaceholder(file) ||
			isExecutableToolingFile(file) ||
			packageRootEntry.Test(packageRelative(file)) {
			return true
		}
		packageDirectory := nearestPackage(file)
		frameworks := packageFrameworks[packageDirectory]
		if appFolder.Test(file) && (packageDirectories[packageDirectory] ||
			frameworks != nil && frameworks.Has("next") && nextAppRoute.Test(packageRelative(file))) {
			return true
		}
		return isFrameworkConventionFile(frameworks, packageRelative(file)) ||
			frameworks != nil && frameworks.Has("next") && inNextSite(file, inventoryFiles)
	}
	return model.EntryPoints{
		IsEntryPoint: func(file string) bool {
			return runtimeEntries[file] || staticAssetFolder.Test(file) || isExecutableEntryPoint(file)
		},
		IsExecutableEntryPoint: isExecutableEntryPoint,
		SiblingUsages:          siblingUsages,
		IsToolingFile:          isToolingFile,
		FrameworkExports:       frameworkExports,
		WorkspacePackages:      workspacePackages,
		WorkspaceEntries:       workspaceEntries,
		IsPrivateApplication: func(file string) bool {
			return privateApplications[nearestPackage(file)]
		},
	}
}

func reactScriptsTestSetup(directory string, manifest jsonObject, scripts []any, inventory map[string]bool) string {
	if jest, ok := asJSONObject(valueOf(manifest, "jest")); ok && jest.Has("setupFilesAfterEnv") {
		return ""
	}
	for _, script := range scripts {
		if script != "react-scripts test" {
			continue
		}
		// CRA resolves exactly one setup file in moduleFileExtensions order.
		for _, extension := range []string{"web.mjs", "mjs", "web.js", "js", "web.ts", "ts", "web.tsx", "tsx", "json", "web.jsx", "jsx"} {
			file := nodepath.Posix.Join(directory, "src/setupTests."+extension)
			if inventory[file] {
				return file
			}
		}
	}
	return ""
}
