// Port of lib/maintainability/quality/cli-caller-reachability.ts.
package architecture

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/module"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var sourceExtensions = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}

func resolutionSuffixes() []string {
	suffixes := []string{""}
	suffixes = append(suffixes, sourceExtensions...)
	for _, extension := range sourceExtensions {
		suffixes = append(suffixes, "/index"+extension)
	}
	return suffixes
}

var typescriptSourcesByRuntimeExtension = map[string][]string{
	".js":  {".ts", ".tsx"},
	".jsx": {".tsx"},
	".mjs": {".mts"},
	".cjs": {".cts"},
}

var skippedDirectories = map[string]bool{
	"node_modules": true,
	".git":         true,
	"dist":         true,
	"build":        true,
	"coverage":     true,
	".next":        true,
	".nuxt":        true,
	".turbo":       true,
	"out":          true,
	"tmp":          true,
}

var cliPathPattern = jsre.MustCompile(`(?:^|\/)(?:seeds?|seeders?|migrations?|scripts?|bin|cli|commands?|tools?|bench|benchmarks?)\/`, "i")

var processArgvPattern = jsre.MustCompile(`\bprocess\.argv\b`, "")

// Go's regexp is enough: the pattern has only escaped dots and a case-insensitive prefix of ASCII letters.
var declarationFileName = regexp.MustCompile(`(?i)\.d\.[cm]?ts$`)

const maxReachabilityHops = 5

type packageImportGraph struct {
	importersByTarget map[string][]string
	cliEntrypoints    map[string]bool
}

// A resolver belongs to one scan. Reuse graphs for the duration of that scan only: the engine's file system carries
// the scan, so the scan-level state stands for the TS WeakMap keyed by the resolver.
var packageGraphCaches = rule.NewKey[*rule.Memo[string, *packageImportGraph]]("architecture.packageGraphCaches")

// `relativeFile` is the path the scan reports, so removing its segments leaves the scan root.
func scanRootOf(fileName string, relativeFile string) string {
	root := tspath.ResolvePath(fileName)
	for segment := range strings.SplitSeq(system.NormalizeSlashes(relativeFile), "/") {
		if segment != "" {
			root = tspath.GetDirectoryPath(root)
		}
	}
	return root
}

// The climb stops at the scan root: a package.json above the project, such as a stray one in the
// home folder, would otherwise make the graph below read every file under it.
func findPackageRoot(fileSystem vfs.FS, fileName string, scanRoot string) string {
	current := tspath.GetDirectoryPath(tspath.ResolvePath(fileName))
	for current != scanRoot && strings.HasPrefix(current, scanRoot) {
		if fileSystem.FileExists(fileSystemPath(tspath.CombinePaths(current, "package.json"))) {
			return current
		}
		current = tspath.GetDirectoryPath(current)
	}
	return scanRoot
}

func isSourceFile(fileName string) bool {
	if declarationFileName.MatchString(fileName) {
		return false
	}
	for _, extension := range sourceExtensions {
		if strings.HasSuffix(fileName, extension) {
			return true
		}
	}
	return false
}

func scanPackageDir(fileSystem vfs.FS, directory string, root string, stack *[]string, files *[]string) {
	entries := fileSystem.GetAccessibleEntries(fileSystemPath(directory))
	for _, name := range entries.Directories {
		if _, linked := entries.Symlinks[name]; linked {
			continue
		}
		if !skippedDirectories[name] {
			*stack = append(*stack, tspath.CombinePaths(directory, name))
		}
	}
	for _, name := range entries.Files {
		if _, linked := entries.Symlinks[name]; linked || !isSourceFile(name) {
			continue
		}
		fullPath := tspath.CombinePaths(directory, name)
		relative := system.NormalizeSlashes(system.RelativePosix(root, fullPath))
		if sharedmisc.TestPathKindInProject(fileSystem, fullPath, func(file string) string { return relative }) == sharedmisc.TestPathNone {
			*files = append(*files, fullPath)
		}
	}
}

func collectPackageSources(fileSystem vfs.FS, root string) []string {
	files := []string{}
	stack := []string{root}
	for len(stack) > 0 {
		directory := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		scanPackageDir(fileSystem, directory, root, &stack, &files)
	}
	return files
}

// fileSystemPath is a native path as the engine's file system keys it: with `/` separators, whatever the platform, so
// the probes the job records are the ones the rest of the engine makes.
func fileSystemPath(nativePath string) string {
	return system.NormalizeSlashes(nativePath)
}

// extensionOf is path.extname.
func extensionOf(file string) string {
	name := file
	if separator := strings.LastIndexAny(name, `/\`); separator >= 0 {
		name = name[separator+1:]
	}
	if name == "." || name == ".." {
		return ""
	}
	dot := strings.LastIndex(name, ".")
	if dot <= 0 {
		return ""
	}
	return name[dot:]
}

// resolveRelativeImport returns ok=false when the TS returns undefined.
func resolveRelativeImport(fromFile string, specifier string, knownFiles map[string]bool) (string, bool) {
	if !strings.HasPrefix(specifier, ".") {
		return "", false
	}
	base := tspath.ResolvePath(tspath.GetDirectoryPath(fromFile), specifier)
	for _, suffix := range resolutionSuffixes() {
		candidate := system.FileKey(base + suffix)
		if knownFiles[candidate] {
			return candidate, true
		}
	}
	// ESM TypeScript imports name the emitted file, such as `./helper.js` for `helper.ts`.
	runtimeExtension := extensionOf(base)
	withoutExtension := base[:len(base)-len(runtimeExtension)]
	for _, sourceExtension := range typescriptSourcesByRuntimeExtension[runtimeExtension] {
		candidate := system.FileKey(withoutExtension + sourceExtension)
		if knownFiles[candidate] {
			return candidate, true
		}
	}
	return "", false
}

// moduleResolutionHost is the file system the TS reaches through ts.sys.
type moduleResolutionHost struct {
	fileSystem       vfs.FS
	currentDirectory string
}

func (host moduleResolutionHost) FS() vfs.FS                  { return host.fileSystem }
func (host moduleResolutionHost) GetCurrentDirectory() string { return host.currentDirectory }

// aliasResolver stands for the TS's `aliasOptions` (compiler options that carry paths or a baseUrl) with the host
// module resolution reads through.
type aliasResolver struct {
	resolver *module.Resolver
}

// loadAliasCompilerOptions returns nil when the TS returns undefined.
func loadAliasCompilerOptions(fileSystem vfs.FS, root string) *aliasResolver {
	configPath := tspath.CombinePaths(root, "tsconfig.json")
	if !fileSystem.FileExists(fileSystemPath(configPath)) {
		return nil
	}
	text, readable := fileSystem.ReadFile(fileSystemPath(configPath))
	if !readable {
		return nil
	}
	normalizedConfigPath := tspath.NormalizePath(configPath)
	config, diagnostics := tsoptions.ParseConfigFileTextToJson(normalizedConfigPath, tspath.Path(normalizedConfigPath), text)
	if len(diagnostics) > 0 {
		return nil
	}
	host := moduleResolutionHost{fileSystem: fileSystem, currentDirectory: tspath.NormalizePath(root)}
	parsed := tsoptions.ParseJsonConfigFileContent(config, host, tspath.NormalizePath(root), nil, "", nil, nil, nil)
	options := maintinputs.ResolverOptions(parsed.CompilerOptions())
	if options.Paths == nil {
		return nil
	}
	return &aliasResolver{resolver: module.NewResolver(host, options, "", "")}
}

// Path aliases such as `@server/...` hide real callers; missing one would misclassify a server helper as CLI-only.
// resolveAliasImport returns ok=false when the TS returns undefined.
func resolveAliasImport(fromFile string, specifier string, knownFiles map[string]bool, aliasOptions *aliasResolver) (string, bool) {
	if aliasOptions == nil || strings.HasPrefix(specifier, ".") {
		return "", false
	}
	resolved, _ := aliasOptions.resolver.ResolveModuleName(specifier, tspath.NormalizePath(fromFile), core.ResolutionModeNone, nil)
	if !resolved.IsResolved() || resolved.IsExternalLibraryImport {
		return "", false
	}
	candidate := system.FileKey(resolved.ResolvedFileName)
	if knownFiles[candidate] {
		return candidate, true
	}
	return "", false
}

func isCliEntrypointSource(fileSystem vfs.FS, filePath string, relativePath string, text string) bool {
	if cliPathPattern.Test(relativePath) {
		return true
	}
	if strings.HasPrefix(text, "#!") || processArgvPattern.Test(text) {
		return true
	}
	return sharedmisc.IsPackageToolingEntry(fileSystem, filePath)
}

func addImporterEdge(importersByTarget map[string][]string, targetKey string, importerKey string) {
	importers, found := importersByTarget[targetKey]
	if !found {
		importersByTarget[targetKey] = []string{importerKey}
		return
	}
	for _, importer := range importers {
		if importer == importerKey {
			return
		}
	}
	importersByTarget[targetKey] = append(importers, importerKey)
}

// importedFiles is `ts.preProcessFile(text, true, true).importedFiles` in source order. typescript-go has no
// token-level pre-processor, so the file is parsed and the module specifiers an import, export-from, import-equals,
// `import()` call, `import("x")` type, `require("x")` call or AMD `define([...])` dependency list names are collected.
// preProcessFile matches the tokens `require ( "x"` and `define (` after any `.` too, so `module.require("x")` counts;
// a call with type arguments or `?.(` does not match them.
func importedFiles(filePath string, text string) []string {
	normalized := tspath.NormalizePath(filePath)
	sourceFile := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: normalized, Path: tspath.Path(normalized)}, text, core.GetScriptKindFromFileName(normalized))
	specifiers := []string{}
	tsx.ForEachDescendant(sourceFile.AsNode(), func(node *ast.Node) {
		switch {
		case ast.IsImportDeclaration(node):
			if ast.IsStringLiteral(node.ModuleSpecifier()) {
				specifiers = append(specifiers, node.ModuleSpecifier().Text())
			}
		case ast.IsExportDeclaration(node):
			if specifier := node.ModuleSpecifier(); specifier != nil && ast.IsStringLiteral(specifier) {
				specifiers = append(specifiers, specifier.Text())
			}
		case ast.IsImportEqualsDeclaration(node):
			reference := node.AsImportEqualsDeclaration().ModuleReference
			if ast.IsExternalModuleReference(reference) && reference.Expression() != nil && ast.IsStringLiteral(reference.Expression()) {
				specifiers = append(specifiers, reference.Expression().Text())
			}
		case ast.IsCallExpression(node):
			specifiers = append(specifiers, callImportedFiles(node)...)
		case ast.IsImportTypeNode(node):
			argument := node.AsImportTypeNode().Argument
			if argument != nil && ast.IsLiteralTypeNode(argument) && ast.IsStringLiteralLike(argument.AsLiteralTypeNode().Literal) {
				specifiers = append(specifiers, argument.AsLiteralTypeNode().Literal.Text())
			}
		}
	})
	return specifiers
}

// callImportedFiles is the specifiers of an `import("x")`, `require("x")` or `define(["x"])` call.
func callImportedFiles(call *ast.Node) []string {
	arguments := tsx.Arguments(call)
	callee := tsx.Unreparse(call.Expression())
	if callee.Kind == ast.KindImportKeyword {
		if len(arguments) > 0 && ast.IsStringLiteralLike(arguments[0]) {
			return []string{arguments[0].Text()}
		}
		return nil
	}
	if call.AsCallExpression().QuestionDotToken != nil || len(call.TypeArguments()) > 0 {
		return nil
	}
	name := callee
	if ast.IsPropertyAccessExpression(callee) {
		name = callee.Name()
	}
	if !ast.IsIdentifier(name) {
		return nil
	}
	switch name.Text() {
	case "require":
		if len(arguments) > 0 && ast.IsStringLiteralLike(arguments[0]) {
			return []string{arguments[0].Text()}
		}
	case "define":
		return defineDependencies(arguments)
	}
	return nil
}

// defineDependencies is the module names of `define([ "a", "b" ], ...)` or `define("name", [ "a" ], ...)`.
func defineDependencies(arguments []*ast.Node) []string {
	dependencyList := 0
	if len(arguments) > 0 && ast.IsStringLiteralLike(arguments[0]) {
		dependencyList = 1
	}
	if len(arguments) <= dependencyList || !ast.IsArrayLiteralExpression(arguments[dependencyList]) {
		return nil
	}
	names := []string{}
	for _, element := range arguments[dependencyList].Elements() {
		if ast.IsStringLiteralLike(element) {
			names = append(names, element.Text())
		}
	}
	return names
}

func buildPackageImportGraph(fileSystem vfs.FS, root string) *packageImportGraph {
	files := collectPackageSources(fileSystem, root)
	knownFiles := map[string]bool{}
	for _, filePath := range files {
		knownFiles[system.FileKey(filePath)] = true
	}
	importersByTarget := map[string][]string{}
	cliEntrypoints := map[string]bool{}
	aliasOptions := loadAliasCompilerOptions(fileSystem, root)

	for _, filePath := range files {
		text, readable := fileSystem.ReadFile(fileSystemPath(filePath))
		if !readable {
			continue
		}
		key := system.FileKey(filePath)
		relative := system.NormalizeSlashes(system.RelativePosix(root, filePath))
		if isCliEntrypointSource(fileSystem, filePath, relative, text) {
			cliEntrypoints[key] = true
		}

		for _, specifier := range importedFiles(filePath, text) {
			targetKey, resolved := resolveRelativeImport(filePath, specifier, knownFiles)
			if !resolved {
				targetKey, resolved = resolveAliasImport(filePath, specifier, knownFiles, aliasOptions)
			}
			if resolved && targetKey != "" && targetKey != key {
				addImporterEdge(importersByTarget, targetKey, key)
			}
		}
	}

	return &packageImportGraph{importersByTarget: importersByTarget, cliEntrypoints: cliEntrypoints}
}

func getPackageImportGraph(fileSystem vfs.FS, root string, scanResolver model.SpecifierResolver) *packageImportGraph {
	if scanResolver == nil {
		return buildPackageImportGraph(fileSystem, root)
	}
	packageGraphCache := packageGraphCaches.InScan(rule.ScanOf(fileSystem), func() *rule.Memo[string, *packageImportGraph] {
		return &rule.Memo[string, *packageImportGraph]{}
	})
	return packageGraphCache.Get(system.FileKey(root), func() *packageImportGraph {
		return buildPackageImportGraph(fileSystem, root)
	})
}

type reachabilityStep struct {
	key  string
	hops int
}

// IsCliOnlyReachableHelper reads the project's package files (fs.readdirSync and friends), so it takes the file
// system first. scanResolver may be nil.
// Returns true when `sourceFile` has at least one importer in its package (never above the scan root
// that `relativeFile` is relative to) and every importer chain
// reaches a CLI or script entrypoint within a small hop bound.
func IsCliOnlyReachableHelper(fileSystem vfs.FS, sourceFile *ast.SourceFile, relativeFile string, scanResolver model.SpecifierResolver) bool {
	root := findPackageRoot(fileSystem, sourceFile.FileName(), scanRootOf(sourceFile.FileName(), relativeFile))
	graph := getPackageImportGraph(fileSystem, root, scanResolver)
	importersByTarget, cliEntrypoints := graph.importersByTarget, graph.cliEntrypoints
	startKey := system.FileKey(sourceFile.FileName())
	directImporters := importersByTarget[startKey]
	if len(directImporters) == 0 {
		return false
	}

	visited := map[string]bool{startKey: true}
	queue := []reachabilityStep{}
	for _, key := range directImporters {
		queue = append(queue, reachabilityStep{key: key, hops: 1})
	}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		key, hops := next.key, next.hops
		if visited[key] {
			continue
		}
		visited[key] = true
		// An entrypoint-looking file that other code imports, such as a CQRS `commands/` handler, may run in a server.
		if _, imported := importersByTarget[key]; cliEntrypoints[key] && !imported {
			continue
		}
		if hops >= maxReachabilityHops {
			return false
		}
		// An importer whose callers are all already visited sits on a cycle that proves nothing about CLI reachability.
		unvisitedParents := []string{}
		for _, parentKey := range importersByTarget[key] {
			if !visited[parentKey] {
				unvisitedParents = append(unvisitedParents, parentKey)
			}
		}
		if len(unvisitedParents) == 0 {
			return false
		}
		for _, parentKey := range unvisitedParents {
			queue = append(queue, reachabilityStep{key: parentKey, hops: hops + 1})
		}
	}
	return true
}
