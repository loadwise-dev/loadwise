package architecture

import (
	"runtime"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/module"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

var sourceExtensions = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}

var cachedResolutionSuffixes = resolutionSuffixes()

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
// the scan, so the scan-level state stands for the TS WeakMap keyed by the resolver. Each entry builds its graph once:
// the programs of a scan run concurrently and reach the same package together, and rule.Memo alone would let every
// one of them build it.
var packageGraphCaches = rule.NewKey[*rule.Memo[string, func() *packageImportGraph]]("architecture.packageGraphCaches")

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
	prefix := tspath.EnsureTrailingDirectorySeparator(scanRoot)
	for current != scanRoot && strings.HasPrefix(current, prefix) {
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
		// Only a file outside every package needs its scan-relative path, so it is computed on demand.
		relativeToRoot := func(string) string { return system.NormalizeSlashes(system.RelativePosix(root, fullPath)) }
		if sharedmisc.TestPathKindInProject(fileSystem, fullPath, relativeToRoot) == sharedmisc.TestPathNone {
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
	for _, suffix := range cachedResolutionSuffixes {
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
// module resolution reads through. The resolver is safe for concurrent use: typescript-go's program loader resolves
// from many goroutines, and its caches are sync maps keyed by directory and specifier.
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

func addImporterEdge(importersByTarget map[string][]string, seenImporters map[string]map[string]struct{}, targetKey string, importerKey string) {
	seen, found := seenImporters[targetKey]
	if !found {
		seen = map[string]struct{}{importerKey: {}}
		seenImporters[targetKey] = seen
		importersByTarget[targetKey] = []string{importerKey}
		return
	}
	if _, exists := seen[importerKey]; exists {
		return
	}
	seen[importerKey] = struct{}{}
	importersByTarget[targetKey] = append(importersByTarget[targetKey], importerKey)
}

// importedFiles is `ts.preProcessFile(text, true, true).importedFiles` in source order.
// It uses typescript-go's lexer directly to avoid building a full AST for every file in a package.
func importedFiles(filePath string, text string) []string {
	if !strings.Contains(text, "import") && !strings.Contains(text, "export") &&
		!strings.Contains(text, "require") && !strings.Contains(text, "define") {
		return nil
	}
	scriptKind := core.GetScriptKindFromFileName(tspath.NormalizePath(filePath))
	s := scanner.NewScanner()
	s.SetSkipTrivia(true)
	if scriptKind == core.ScriptKindJSX || scriptKind == core.ScriptKindTSX {
		s.SetLanguageVariant(core.LanguageVariantJSX)
	} else {
		s.SetLanguageVariant(core.LanguageVariantStandard)
	}
	s.SetText(text)

	lexer := importLexer{scanner: s, token: s.Scan(), previous: ast.KindUnknown}
	for lexer.token != ast.KindEndOfFile {
		switch lexer.token {
		case ast.KindImportKeyword:
			if lexer.previous == ast.KindDotToken || lexer.previous == ast.KindQuestionDotToken {
				lexer.next()
				continue
			}
			lexer.next()
			if lexer.token == ast.KindOpenParenToken {
				lexer.takeCallSpecifier()
				continue
			}
			if lexer.token == ast.KindDotToken {
				// `import.meta`
				lexer.next()
				continue
			}
			lexer.scanFromClause(true)
			continue
		case ast.KindExportKeyword:
			if lexer.previous == ast.KindDotToken || lexer.previous == ast.KindQuestionDotToken {
				lexer.next()
				continue
			}
			lexer.next()
			if lexer.token == ast.KindTypeKeyword {
				lexer.next()
			}
			if lexer.token == ast.KindAsteriskToken || lexer.token == ast.KindOpenBraceToken {
				lexer.scanFromClause(false)
			}
			continue
		case ast.KindRequireKeyword:
			if lexer.previous == ast.KindQuestionDotToken {
				lexer.next()
				continue
			}
			lexer.next()
			lexer.takeCallSpecifier()
			continue
		case ast.KindIdentifier:
			name := s.TokenValue()
			if (name == "require" || name == "define") && lexer.previous != ast.KindQuestionDotToken {
				lexer.next()
				lexer.takeLoaderArguments(name)
				continue
			}
		}
		lexer.next()
	}
	return lexer.specifiers
}

// importLexer walks the tokens of one file, collecting the module specifiers it names.
type importLexer struct {
	scanner        *scanner.Scanner
	token          ast.Kind
	previous       ast.Kind
	templateDepths []int
	specifiers     []string
}

// next advances one token, reading the `}` that closes a template substitution as the rest of the template.
func (lexer *importLexer) next() {
	lexer.previous = lexer.token
	if lexer.token == ast.KindTemplateHead {
		lexer.templateDepths = append(lexer.templateDepths, 0)
	} else if lexer.token == ast.KindOpenBraceToken && len(lexer.templateDepths) > 0 {
		lexer.templateDepths[len(lexer.templateDepths)-1]++
	} else if lexer.token == ast.KindCloseBraceToken && len(lexer.templateDepths) > 0 {
		if lexer.templateDepths[len(lexer.templateDepths)-1] == 0 {
			lexer.token = lexer.scanner.ReScanTemplateToken(false)
			if lexer.token == ast.KindTemplateTail {
				lexer.templateDepths = lexer.templateDepths[:len(lexer.templateDepths)-1]
			}
			return
		}
		lexer.templateDepths[len(lexer.templateDepths)-1]--
	}
	lexer.token = lexer.scanner.Scan()
}

func (lexer *importLexer) atStringLike() bool {
	return lexer.token == ast.KindStringLiteral || lexer.token == ast.KindNoSubstitutionTemplateLiteral
}

// takeSpecifier records the current token and moves past it when it is a string.
func (lexer *importLexer) takeSpecifier() {
	if lexer.atStringLike() {
		lexer.specifiers = append(lexer.specifiers, lexer.scanner.TokenValue())
		lexer.next()
	}
}

// takeCallSpecifier records the string argument of a call whose `(` is the current token, if it is one.
func (lexer *importLexer) takeCallSpecifier() {
	if lexer.token == ast.KindOpenParenToken {
		lexer.next()
		lexer.takeSpecifier()
	}
}

// takeLoaderArguments records what `require(...)` or `define(...)` names; the current token follows the callee.
func (lexer *importLexer) takeLoaderArguments(callee string) {
	if lexer.token != ast.KindOpenParenToken {
		return
	}
	lexer.next()
	if callee == "require" {
		lexer.takeSpecifier()
		return
	}
	// define(["a", "b"], ...) or define("id", ["a", "b"], ...)
	if lexer.atStringLike() {
		lexer.next()
		if lexer.token != ast.KindCommaToken {
			return
		}
		lexer.next()
	}
	if lexer.token != ast.KindOpenBracketToken {
		return
	}
	lexer.next()
	for lexer.atStringLike() {
		lexer.takeSpecifier()
		if lexer.token != ast.KindCommaToken {
			break
		}
		lexer.next()
	}
}

// scanFromClause scans after `import`/`export` header tokens until a `from "x"` specifier or header boundary.
// When `allowSideEffect` is true, an immediate string literal matches `import "x"`.
func (lexer *importLexer) scanFromClause(allowSideEffect bool) {
	if allowSideEffect && lexer.token == ast.KindStringLiteral {
		lexer.takeSpecifier()
		return
	}
	braceDepth := 0
	for lexer.token != ast.KindEndOfFile {
		switch lexer.token {
		case ast.KindOpenBraceToken:
			braceDepth++
			lexer.next()
		case ast.KindCloseBraceToken:
			if braceDepth > 0 {
				braceDepth--
				lexer.next()
				continue
			}
			return
		case ast.KindFromKeyword:
			if braceDepth == 0 {
				lexer.next()
				if lexer.token == ast.KindStringLiteral {
					lexer.takeSpecifier()
				}
				return
			}
			lexer.next()
		case ast.KindSemicolonToken:
			return
		case ast.KindRequireKeyword:
			// `import x = require("...")`
			if braceDepth == 0 {
				lexer.next()
				lexer.takeCallSpecifier()
				return
			}
			lexer.next()
		case ast.KindImportKeyword, ast.KindExportKeyword:
			if braceDepth == 0 {
				return
			}
			lexer.next()
		default:
			if braceDepth == 0 && (lexer.token == ast.KindFunctionKeyword || lexer.token == ast.KindClassKeyword ||
				lexer.token == ast.KindConstKeyword || lexer.token == ast.KindLetKeyword || lexer.token == ast.KindVarKeyword ||
				lexer.token == ast.KindInterfaceKeyword || lexer.token == ast.KindEnumKeyword || lexer.token == ast.KindNamespaceKeyword ||
				lexer.token == ast.KindDefaultKeyword || lexer.token == ast.KindAsyncKeyword || lexer.token == ast.KindDeclareKeyword) {
				return
			}
			lexer.next()
		}
	}
}

// aliasLoad is loadAliasCompilerOptions run beside the source walk: its resolver, or the panic it raised.
type aliasLoad struct {
	resolver *aliasResolver
	panicked any
}

func buildPackageImportGraph(fileSystem vfs.FS, root string) *packageImportGraph {
	// Parsing the tsconfig lists its include specs across the tree; it reads only the file system, so it overlaps the
	// source walk, whose test-path checks share per-program maps and stay on this goroutine.
	aliasOptionsReady := make(chan aliasLoad, 1)
	go func() {
		// A panic is handed to the caller, where it would have surfaced when the parse ran on this goroutine.
		defer func() {
			if recovered := recover(); recovered != nil {
				aliasOptionsReady <- aliasLoad{panicked: recovered}
			}
		}()
		aliasOptionsReady <- aliasLoad{resolver: loadAliasCompilerOptions(fileSystem, root)}
	}()
	files := collectPackageSources(fileSystem, root)
	knownFiles := make(map[string]bool, len(files))
	for _, filePath := range files {
		knownFiles[system.FileKey(filePath)] = true
	}
	importersByTarget := map[string][]string{}
	seenImporters := map[string]map[string]struct{}{}
	cliEntrypoints := map[string]bool{}
	loaded := <-aliasOptionsReady
	if loaded.panicked != nil {
		panic(loaded.panicked)
	}
	aliasOptions := loaded.resolver

	type fileEdges struct {
		key     string
		isCli   bool
		targets []string
	}
	scanOne := func(filePath string) (fileEdges, bool) {
		text, readable := fileSystem.ReadFile(fileSystemPath(filePath))
		if !readable {
			return fileEdges{}, false
		}
		key := system.FileKey(filePath)
		relative := system.NormalizeSlashes(system.RelativePosix(root, filePath))
		isCli := cliPathPattern.Test(relative) || strings.HasPrefix(text, "#!") || processArgvPattern.Test(text)
		var targets []string
		for _, specifier := range importedFiles(filePath, text) {
			targetKey, resolved := resolveRelativeImport(filePath, specifier, knownFiles)
			if !resolved {
				targetKey, resolved = resolveAliasImport(filePath, specifier, knownFiles, aliasOptions)
			}
			if resolved && targetKey != "" && targetKey != key {
				targets = append(targets, targetKey)
			}
		}
		return fileEdges{key: key, isCli: isCli, targets: targets}, true
	}

	if len(files) < 16 {
		for _, filePath := range files {
			edge, ok := scanOne(filePath)
			if !ok {
				continue
			}
			if edge.isCli || sharedmisc.IsPackageToolingEntry(fileSystem, filePath) {
				cliEntrypoints[edge.key] = true
			}
			for _, targetKey := range edge.targets {
				addImporterEdge(importersByTarget, seenImporters, targetKey, edge.key)
			}
		}
		return &packageImportGraph{importersByTarget: importersByTarget, cliEntrypoints: cliEntrypoints}
	}

	results := make([]fileEdges, len(files))
	valid := make([]bool, len(files))
	parallel.For(len(files), runtime.GOMAXPROCS(0), func(index int) {
		results[index], valid[index] = scanOne(files[index])
	})
	for i, filePath := range files {
		if !valid[i] {
			continue
		}
		edge := results[i]
		if edge.isCli || sharedmisc.IsPackageToolingEntry(fileSystem, filePath) {
			cliEntrypoints[edge.key] = true
		}
		for _, targetKey := range edge.targets {
			addImporterEdge(importersByTarget, seenImporters, targetKey, edge.key)
		}
	}
	return &packageImportGraph{importersByTarget: importersByTarget, cliEntrypoints: cliEntrypoints}
}

func getPackageImportGraph(fileSystem vfs.FS, root string, scanResolver model.SpecifierResolver) *packageImportGraph {
	if scanResolver == nil {
		return buildPackageImportGraph(fileSystem, root)
	}
	packageGraphCache := packageGraphCaches.InScan(rule.ScanOf(fileSystem), func() *rule.Memo[string, func() *packageImportGraph] {
		return &rule.Memo[string, func() *packageImportGraph]{}
	})
	return packageGraphCache.Get(system.FileKey(root), func() func() *packageImportGraph {
		return sync.OnceValue(func() *packageImportGraph { return buildPackageImportGraph(fileSystem, root) })
	})()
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
