// Port of lib/performance/query-loops/transaction-context-routing.ts.
package queryloopstransaction

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// TypeormDialect is the SQL comment and quoting rules of the TypeORM driver the analyzed query runs on.
type TypeormDialect string

const (
	TypeormDialectMysql   TypeormDialect = "mysql"
	TypeormDialectOther   TypeormDialect = "other"
	TypeormDialectUnknown TypeormDialect = "unknown"
)

const mongooseSettingName = "transactionAsyncLocalStorage"

var relativeExtensions = []string{"", ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}
var sourceExtensions = map[string][]string{
	".js":  {".ts", ".tsx"},
	".mjs": {".mts"},
	".cjs": {".cts"},
}

// routedPrograms is the WeakMap of the TS: per program, per source file, per library.
var routedProgramsKey = rule.NewKey[map[*ast.SourceFile]map[string]bool]("queryloopstransaction.routedPrograms")

// typeormDialectCache is the `typeormDialects` WeakMap of the TS, kept per program.
type typeormDialectCache struct {
	known   bool
	dialect TypeormDialect
}

var typeormDialectsKey = rule.NewKey[*typeormDialectCache]("queryloopstransaction.typeormDialects")

// mongooseSettingState is 'enabled' | 'disabled' | 'unknown'; "" is undefined.
type mongooseSettingState string

const (
	mongooseEnabled  mongooseSettingState = "enabled"
	mongooseDisabled mongooseSettingState = "disabled"
	mongooseUnknown  mongooseSettingState = "unknown"
)

func booleanSetting(node *ast.Node, typeChecker *checker.Checker) mongooseSettingState {
	var value *ast.Node
	if node != nil {
		value = skipOuterExpressions(node)
	}
	seen := map[*ast.Node]bool{}
	for value != nil && ast.IsIdentifier(value) {
		if seen[value] {
			return mongooseUnknown
		}
		seen[value] = true
		value = sharedmisc.ConstInitializer(value, typeChecker)
	}
	if value != nil && value.Kind == ast.KindTrueKeyword {
		return mongooseEnabled
	}
	if value != nil && value.Kind == ast.KindFalseKeyword {
		return mongooseDisabled
	}
	return mongooseUnknown
}

// enablesSequelizeCls is `Sequelize.useCLS(namespace)`.
func enablesSequelizeCls(node *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(node) || len(astkit.Arguments(node)) == 0 {
		return false
	}
	callee := skipOuterExpressions(expressionOf(node))
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "useCLS" {
		return false
	}
	receiver := skipOuterExpressions(expressionOf(callee))
	binding := importedMemberOrBinding(receiver, typeChecker)
	if binding == nil || binding.Module != "sequelize" || binding.Exported == nil {
		return false
	}
	return *binding.Exported == "Sequelize" || *binding.Exported == "default" || *binding.Exported == "*"
}

// importedMemberOrBinding is `importedMember(node, checker) ?? resolveImportedBinding(node, checker)`.
func importedMemberOrBinding(node *ast.Node, typeChecker *checker.Checker) *model.ModuleBinding {
	if binding := coresyntaxast.ImportedMember(node, typeChecker); binding != nil {
		return binding
	}
	return coresyntaxast.ResolveImportedBinding(node, typeChecker, nil)
}

// mongooseSetting: the singleton setter accepts a setting name or an object of settings. "" is undefined.
func mongooseSetting(node *ast.Node, typeChecker *checker.Checker) mongooseSettingState {
	if !ast.IsCallExpression(node) {
		return ""
	}
	setter := coresyntaxast.ImportedMember(expressionOf(node), typeChecker)
	if setter == nil || setter.Module != "mongoose" || setter.Exported == nil || *setter.Exported != "set" {
		return ""
	}
	arguments := astkit.Arguments(node)
	if len(arguments) == 0 {
		return ""
	}
	setting := arguments[0]
	var value *ast.Node
	if len(arguments) > 1 {
		value = arguments[1]
	}
	key := skipOuterExpressions(setting)
	if ast.IsObjectLiteralExpression(key) {
		option, unknown := coresyntaxast.EffectiveProperty(key, mongooseSettingName, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
		if option == nil && !unknown {
			return ""
		}
		if option != nil && ast.IsShorthandPropertyAssignment(option) {
			return booleanSetting(option.Name(), typeChecker)
		}
		if option != nil && ast.IsPropertyAssignment(option) {
			return booleanSetting(tsx.Unreparse(option.Initializer()), typeChecker)
		}
		return booleanSetting(nil, typeChecker)
	}
	if !ast.IsStringLiteralLike(key) {
		// A computed name this call resolves to could be the setting: do not let it preserve an enabled value.
		if value != nil {
			return mongooseUnknown
		}
		return ""
	}
	if key.Text() != mongooseSettingName || value == nil {
		return ""
	}
	return booleanSetting(value, typeChecker)
}

// runsWhileModuleLoads: whether a call runs while its module loads: a bare statement, a `void` or parenthesised call, or a
// top-level variable initializer. A conditional branch, loop or function body may not run at load, so
// it cannot prove routing; an identical-looking expression inside one is ignored.
func runsWhileModuleLoads(node *ast.Node, file *ast.SourceFile) bool {
	current := node
	for {
		parent := parentOf(current)
		if parent == nil {
			return false
		}
		if ast.IsParenthesizedExpression(parent) || ast.IsVoidExpression(parent) {
			current = parent
			continue
		}
		if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == current {
			statement := parentOf(parentOf(parent))
			return ast.IsVariableStatement(statement) && parentOf(statement) == file.AsNode()
		}
		return ast.IsExpressionStatement(parent) && parentOf(parent) == file.AsNode()
	}
}

// fileMongooseSetting is the Mongoose setting a file establishes while loading; "" is undefined.
func fileMongooseSetting(file *ast.SourceFile, typeChecker *checker.Checker) mongooseSettingState {
	if file.IsDeclarationFile || !strings.Contains(file.Text(), mongooseSettingName) {
		return ""
	}
	var effective mongooseSettingState
	mayDisable := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		state := mongooseSetting(node, typeChecker)
		if state != "" {
			if runsWhileModuleLoads(node, file) {
				effective = state
			} else if state != mongooseEnabled {
				mayDisable = true
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(file.AsNode())
	if mayDisable {
		return mongooseUnknown
	}
	return effective
}

func enablesSequelizeRouting(file *ast.SourceFile, typeChecker *checker.Checker) bool {
	if file.IsDeclarationFile || !strings.Contains(file.Text(), "useCLS") {
		return false
	}
	for _, statement := range tsx.Statements(file.AsNode()) {
		enabled := false
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			if enabled {
				return
			}
			if ast.IsCallExpression(node) && enablesSequelizeCls(node, typeChecker) && runsWhileModuleLoads(node, file) {
				enabled = true
				return
			}
			tsx.ForEachChild(node, visit)
		}
		visit(statement)
		if enabled {
			return true
		}
	}
	return false
}

func normalizeSlashes(fileName string) string {
	return strings.ReplaceAll(fileName, "\\", "/")
}

func resolveModuleFile(specifier *ast.Node, fromFile *ast.SourceFile, typeChecker *checker.Checker, filesByPath map[string]*ast.SourceFile) *ast.SourceFile {
	if symbol := typeChecker.GetSymbolAtLocation(specifier); symbol != nil && len(symbol.Declarations) > 0 {
		resolved := sourceFileOf(symbol.Declarations[0])
		if resolved != nil {
			if _, ok := filesByPath[normalizeSlashes(resolved.FileName())]; ok {
				return resolved
			}
		}
	}
	if !ast.IsStringLiteral(specifier) || (!strings.HasPrefix(specifier.Text(), "./") && !strings.HasPrefix(specifier.Text(), "../")) {
		return nil
	}
	baseDir := nodepath.Posix.Dirname(normalizeSlashes(fromFile.FileName()))
	target := nodepath.Posix.Normalize(nodepath.Posix.Join(baseDir, specifier.Text()))
	extension := nodepath.Posix.Extname(target)
	if replacements, ok := sourceExtensions[extension]; ok {
		stem := target[:len(target)-len(extension)]
		for _, replacement := range replacements {
			if source, found := filesByPath[stem+replacement]; found {
				return source
			}
		}
		return filesByPath[target]
	}
	for _, extension := range relativeExtensions {
		if direct, ok := filesByPath[target+extension]; ok {
			return direct
		}
	}
	for _, extension := range []string{".ts", ".tsx", ".js", ".jsx"} {
		if index, ok := filesByPath[target+"/index"+extension]; ok {
			return index
		}
	}
	return nil
}

// executesOnStartup is a top-level statement or awaited dynamic import: module loading that runs at startup. A require or
// import inside a function or a conditional branch does not prove the setup module loads.
func executesOnStartup(call *ast.Node) bool {
	node := call
	for {
		parent := parentOf(node)
		if parent == nil {
			return false
		}
		if ast.IsSourceFile(parent) {
			return true
		}
		if !ast.IsParenthesizedExpression(parent) &&
			!ast.IsExpressionStatement(parent) &&
			!ast.IsVariableDeclaration(parent) &&
			!ast.IsVariableDeclarationList(parent) &&
			!ast.IsVariableStatement(parent) &&
			!ast.IsAwaitExpression(parent) &&
			!ast.IsVoidExpression(parent) {
			return false
		}
		node = parent
	}
}

// aliasedSymbol is the symbol an import or export specifier aliases, or the symbol itself for a plain declaration.
func aliasedSymbol(name *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol == nil {
		return nil
	}
	if symbol.Flags&ast.SymbolFlagsAlias != 0 {
		return typeChecker.GetAliasedSymbol(symbol)
	}
	return symbol
}

// importRunsCode is whether TypeScript emits a runtime load for the named binding. With verbatimModuleSyntax off, a
// binding that only names a type, or a value used only in type positions, is erased.
func importRunsCode(name *ast.Node, typeChecker *checker.Checker) bool {
	target := aliasedSymbol(name, typeChecker)
	if target == nil || target.Flags&ast.SymbolFlagsValue == 0 {
		return false
	}
	for _, reference := range coresyntaxast.ReferencesOf(name, sourceFileOf(name).AsNode(), typeChecker) {
		if !sharedmisc.IsTypeOnlyReference(reference) {
			return true
		}
	}
	return false
}

// exportRunsCode: a re-export keeps the module load when it re-exports a value; a type-only re-export is erased.
func exportRunsCode(name *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(name) {
		return false
	}
	target := aliasedSymbol(name, typeChecker)
	return target != nil && target.Flags&ast.SymbolFlagsValue != 0
}

// importRuns is whether an import declaration loads its module at runtime: side-effect and namespace loads do, and
// so do named or default bindings TypeScript does not erase.
func importRuns(statement *ast.Node, typeChecker *checker.Checker) bool {
	clause := statement.ImportClause()
	if clause == nil {
		return true
	}
	if clause.IsTypeOnly() {
		return false
	}
	if clause.Name() != nil && importRunsCode(clause.Name(), typeChecker) {
		return true
	}
	bindings := clause.AsImportClause().NamedBindings
	if bindings == nil {
		return false
	}
	if ast.IsNamespaceImport(bindings) {
		return importRunsCode(bindings.Name(), typeChecker)
	}
	for _, element := range bindings.Elements() {
		if !element.IsTypeOnly() && importRunsCode(element.Name(), typeChecker) {
			return true
		}
	}
	return false
}

func exportRuns(statement *ast.Node, typeChecker *checker.Checker) bool {
	if statement.IsTypeOnly() {
		return false
	}
	clause := statement.AsExportDeclaration().ExportClause
	if clause == nil {
		return true
	}
	if ast.IsNamespaceExport(clause) {
		return true
	}
	for _, element := range clause.Elements() {
		if !element.IsTypeOnly() && exportRunsCode(element.Name(), typeChecker) {
			return true
		}
	}
	return false
}

// fileImports: `runtime` keeps only the module loads TypeScript emits; `all` counts every import declaration, so a
// module reached only through erased imports is still not mistaken for an entry that nothing imports.
type fileImports struct {
	runtime []*ast.SourceFile
	all     []*ast.SourceFile
}

// directImports: both edge kinds come from one walk of the file.
func directImports(file *ast.SourceFile, typeChecker *checker.Checker, filesByPath map[string]*ast.SourceFile) fileImports {
	runtime := []*ast.SourceFile{}
	all := []*ast.SourceFile{}
	add := func(specifier *ast.Node, runs bool) {
		target := resolveModuleFile(specifier, file, typeChecker, filesByPath)
		if target == nil || target == file {
			return
		}
		all = append(all, target)
		if runs {
			runtime = append(runtime, target)
		}
	}
	for _, statement := range tsx.Statements(file.AsNode()) {
		if ast.IsImportDeclaration(statement) {
			add(tsx.Unreparse(statement.ModuleSpecifier()), importRuns(statement, typeChecker))
		} else if ast.IsExportDeclaration(statement) && statement.ModuleSpecifier() != nil {
			add(tsx.Unreparse(statement.ModuleSpecifier()), exportRuns(statement, typeChecker))
		}
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsCallExpression(node) && expressionOf(node).Kind == ast.KindImportKeyword {
			arguments := astkit.Arguments(node)
			if len(arguments) == 1 && ast.IsStringLiteral(arguments[0]) && executesOnStartup(node) {
				add(arguments[0], true)
			}
			return
		}
		if ast.IsCallExpression(node) && coresyntaxast.IsUnshadowedGlobal(expressionOf(node), "require", typeChecker) {
			arguments := astkit.Arguments(node)
			if len(arguments) == 1 && ast.IsStringLiteral(arguments[0]) && executesOnStartup(node) {
				add(arguments[0], true)
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(file.AsNode())
	return fileImports{runtime: runtime, all: all}
}

// importGraph: the file lists keep the order of the TypeScript Maps and Sets they stand for.
type importGraph struct {
	files      []*ast.SourceFile
	edges      map[*ast.SourceFile][]*ast.SourceFile
	importers  map[*ast.SourceFile][]*ast.SourceFile
	entries    []*ast.SourceFile
	entryPaths map[*ast.SourceFile][]*ast.SourceFile
}

// importGraphHolder is the program's `importGraphs` WeakMap entry; graph is nil until one is cached.
type importGraphHolder struct {
	graph *importGraph
}

var importGraphsKey = rule.NewKey[*importGraphHolder]("queryloopstransaction.importGraphs")

func buildImportGraph(files []*ast.SourceFile, typeChecker *checker.Checker) *importGraph {
	filesByPath := map[string]*ast.SourceFile{}
	for _, file := range files {
		filesByPath[normalizeSlashes(file.FileName())] = file
	}
	imports := make(map[*ast.SourceFile]fileImports, len(files))
	for _, file := range files {
		imports[file] = directImports(file, typeChecker, filesByPath)
	}
	edges := make(map[*ast.SourceFile][]*ast.SourceFile, len(files))
	for _, file := range files {
		edges[file] = imports[file].runtime
	}
	importers := make(map[*ast.SourceFile][]*ast.SourceFile, len(files))
	for _, file := range files {
		importers[file] = []*ast.SourceFile{}
	}
	for _, file := range files {
		for _, target := range edges[file] {
			if list, ok := importers[target]; ok {
				importers[target] = append(list, file)
			}
		}
	}
	anyImporter := make(map[*ast.SourceFile]bool, len(files))
	for _, file := range files {
		for _, target := range imports[file].all {
			anyImporter[target] = true
		}
	}
	entries := []*ast.SourceFile{}
	for _, file := range files {
		if !anyImporter[file] {
			entries = append(entries, file)
		}
	}
	return &importGraph{files: files, edges: edges, importers: importers, entries: entries, entryPaths: map[*ast.SourceFile][]*ast.SourceFile{}}
}

// projectSourceFiles is `(program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? [])`.
func projectSourceFiles(program *compiler.Program) []*ast.SourceFile {
	return program.GetSourceFiles()
}

func importGraphFor(context *rule.Context, sourceFile *ast.SourceFile) *importGraph {
	holder := importGraphsKey.InProgram(context.Program, func() *importGraphHolder { return &importGraphHolder{} })
	cached := holder.graph
	var files []*ast.SourceFile
	if cached != nil {
		files = cached.files
	} else {
		for _, file := range projectSourceFiles(context.Program.TS) {
			if !file.IsDeclarationFile {
				files = append(files, file)
			}
		}
	}
	for _, file := range files {
		if file == sourceFile {
			if cached != nil {
				return cached
			}
			graph := buildImportGraph(files, context.Checker)
			holder.graph = graph
			return graph
		}
	}
	return buildImportGraph(append(append([]*ast.SourceFile{}, files...), sourceFile), context.Checker)
}

// reachableFiles is every module reachable from `starts` through runtime module loading edges.
func reachableFiles(starts []*ast.SourceFile, edges map[*ast.SourceFile][]*ast.SourceFile) []*ast.SourceFile {
	visited := map[*ast.SourceFile]bool{}
	queue := []*ast.SourceFile{}
	for _, start := range starts {
		if !visited[start] {
			visited[start] = true
			queue = append(queue, start)
		}
	}
	for index := 0; index < len(queue); index++ {
		for _, next := range edges[queue[index]] {
			if visited[next] {
				continue
			}
			visited[next] = true
			queue = append(queue, next)
		}
	}
	return queue
}

// entryPath is the modules an entry loads at startup, computed once per program.
func entryPath(graph *importGraph, entry *ast.SourceFile) []*ast.SourceFile {
	if known, ok := graph.entryPaths[entry]; ok {
		return known
	}
	loaded := reachableFiles([]*ast.SourceFile{entry}, graph.edges)
	graph.entryPaths[entry] = loaded
	return loaded
}

// startupPathsFor lists the modules each non-test startup path loads. A test entry imports the module instead of
// starting the application, so it adds no runtime path. Without a non-test entry no startup path is proven at all.
func startupPathsFor(context *rule.Context, sourceFile *ast.SourceFile, graph *importGraph) [][]*ast.SourceFile {
	importers := map[*ast.SourceFile]bool{}
	for _, file := range reachableFiles([]*ast.SourceFile{sourceFile}, graph.importers) {
		importers[file] = true
	}
	entryLoads := [][]*ast.SourceFile{}
	for _, entry := range graph.entries {
		if importers[entry] && sharedmisc.ClassifyExecutionContext(context.FS(), entry, nil).Runtime != sharedmisc.RuntimeTestFixture {
			entryLoads = append(entryLoads, entryPath(graph, entry))
		}
	}
	return entryLoads
}

// mongooseRoutingIn is the effective Mongoose setting over the modules one startup path loads. Module order is unknown when
// separate files set different values, so only one proven enabled value with no disable counts.
func mongooseRoutingIn(files []*ast.SourceFile, typeChecker *checker.Checker) bool {
	hasEnabled := false
	hasDisabledOrUnknown := false
	for _, file := range files {
		switch fileMongooseSetting(file, typeChecker) {
		case mongooseEnabled:
			hasEnabled = true
		case mongooseDisabled, mongooseUnknown:
			hasDisabledOrUnknown = true
		}
	}
	return hasEnabled && !hasDisabledOrUnknown
}

// IsContextRouted is isContextRouted of transaction-context-routing.ts: whether the project's observable settings
// establish automatic transaction binding.
func IsContextRouted(library string, context *rule.Context, sourceFile *ast.SourceFile) bool {
	if library != "Mongoose" && library != "Sequelize" {
		return false
	}
	byFile := routedProgramsKey.InProgram(context.Program, func() map[*ast.SourceFile]map[string]bool {
		return map[*ast.SourceFile]map[string]bool{}
	})
	cache := byFile[sourceFile]
	if cache == nil {
		cache = map[string]bool{}
		byFile[sourceFile] = cache
	}
	if cached, ok := cache[library]; ok {
		return cached
	}

	// One import graph per program: startup reachability is then a single traversal per source file
	// and one cached traversal per entry, rather than a graph rebuild for every candidate.
	graph := importGraphFor(context, sourceFile)
	entryLoads := startupPathsFor(context, sourceFile, graph)
	// Each entry evaluates its own startup closure: a worker that loads a later module disabling the
	// setting runs without routing even when a shared module enabled it, and two entries that enable it
	// in their own setup modules still route on every path.
	routed := len(entryLoads) > 0
	for _, files := range entryLoads {
		if !routed {
			break
		}
		if library == "Mongoose" {
			routed = mongooseRoutingIn(files, context.Checker)
			continue
		}
		routed = false
		for _, file := range files {
			if enablesSequelizeRouting(file, context.Checker) {
				routed = true
				break
			}
		}
	}
	cache[library] = routed
	return routed
}

// typeormDriverType is the driver type a `new DataSource({ type })` or `createConnection({ type })` names; ok is false
// where TypeScript returns undefined.
func typeormDriverType(node *ast.Node, typeChecker *checker.Checker) (string, bool) {
	if !ast.IsNewExpression(node) && !ast.IsCallExpression(node) {
		return "", false
	}
	arguments := astkit.Arguments(node)
	if len(arguments) == 0 {
		return "", false
	}
	callee := skipOuterExpressions(expressionOf(node))
	binding := importedMemberOrBinding(callee, typeChecker)
	if binding == nil || binding.Module != "typeorm" || binding.Exported == nil ||
		(*binding.Exported != "DataSource" && *binding.Exported != "createConnection") {
		return "", false
	}
	options := skipOuterExpressions(arguments[0])
	if !ast.IsObjectLiteralExpression(options) {
		return "", false
	}
	typeProp, _ := coresyntaxast.EffectiveProperty(options, "type", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if typeProp == nil || !ast.IsPropertyAssignment(typeProp) {
		return "", false
	}
	value := skipOuterExpressions(tsx.Unreparse(typeProp.Initializer()))
	if ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	return "", false
}

// TypeormDriverDialect is typeormDriverDialect of transaction-context-routing.ts: a mixed-driver or undeclared project
// cannot say which rules parse a query, and the difference decides writes: MySQL reads `#` as a line comment while
// other dialects read an operator.
func TypeormDriverDialect(program *compiler.Program, typeChecker *checker.Checker, sourceFile *ast.SourceFile) TypeormDialect {
	cache := typeormDialectsKey.InProgram(rule.ProgramOf(program), func() *typeormDialectCache { return &typeormDialectCache{} })
	if cache.known {
		return cache.dialect
	}
	programFiles := projectSourceFiles(program)
	files := programFiles
	if !containsSourceFile(programFiles, sourceFile) {
		files = append(append([]*ast.SourceFile{}, programFiles...), sourceFile)
	}
	hasMysql := false
	hasNonMysql := false
	for _, file := range files {
		if file.IsDeclarationFile || (!strings.Contains(file.Text(), "DataSource") && !strings.Contains(file.Text(), "createConnection")) {
			continue
		}
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			driver, ok := typeormDriverType(node, typeChecker)
			if ok && (driver == "mysql" || driver == "mariadb") {
				hasMysql = true
			} else if ok {
				hasNonMysql = true
			}
			tsx.ForEachChild(node, visit)
		}
		visit(file.AsNode())
	}
	dialect := TypeormDialectUnknown
	if hasMysql && !hasNonMysql {
		dialect = TypeormDialectMysql
	} else if hasNonMysql && !hasMysql {
		dialect = TypeormDialectOther
	}
	cache.known = true
	cache.dialect = dialect
	return dialect
}

func containsSourceFile(files []*ast.SourceFile, wanted *ast.SourceFile) bool {
	for _, file := range files {
		if file == wanted {
			return true
		}
	}
	return false
}

// unwrapMongooseValue: `new mongoose.Mongoose()` creates an instance with its own settings, and the package default's
// setting does not route another instance's models or transactions.
func unwrapMongooseValue(node *ast.Node) *ast.Node {
	value := skipOuterExpressions(node)
	for ast.IsAwaitExpression(value) {
		value = skipOuterExpressions(expressionOf(value))
	}
	return value
}

func isMongooseConstructor(expression *ast.Node, typeChecker *checker.Checker) bool {
	binding := importedMemberOrBinding(expression, typeChecker)
	return binding != nil && binding.Module == "mongoose" && binding.Exported != nil && *binding.Exported == "Mongoose"
}

// mongooseChainReceiver is the instance behind a chain step: `custom.model(...)` and `custom.connection` are the instance's.
func mongooseChainReceiver(value *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if ast.IsCallExpression(value) {
		callee := skipOuterExpressions(expressionOf(value))
		return ast.IsPropertyAccessExpression(callee) && separateMongooseInstance(expressionOf(callee), typeChecker, depth+1)
	}
	if ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value) {
		return separateMongooseInstance(expressionOf(value), typeChecker, depth+1)
	}
	return false
}

func separateMongooseAlias(identifier *ast.Node, typeChecker *checker.Checker, depth int) bool {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || symbol.Flags&ast.SymbolFlagsAlias == 0 {
		return false
	}
	aliased := typeChecker.GetAliasedSymbol(symbol)
	if aliased == nil {
		return false
	}
	for _, target := range aliased.Declarations {
		if !sourceFileOf(target).IsDeclarationFile &&
			ast.IsVariableDeclaration(target) &&
			tsx.Unreparse(target.Initializer()) != nil &&
			separateMongooseInstance(tsx.Unreparse(target.Initializer()), typeChecker, depth+1) {
			return true
		}
	}
	return false
}

func separateMongooseDeclaration(identifier *ast.Node, declaration *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if sourceFileOf(declaration).IsDeclarationFile {
		return false
	}
	if ast.IsVariableDeclaration(declaration) {
		initializer := tsx.Unreparse(declaration.Initializer())
		return initializer != nil && separateMongooseInstance(initializer, typeChecker, depth+1)
	}
	if !ast.IsImportSpecifier(declaration) && !ast.IsImportClause(declaration) && !ast.IsNamespaceImport(declaration) {
		return false
	}
	return separateMongooseAlias(identifier, typeChecker, depth)
}

func separateMongooseInstance(node *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if depth > 4 {
		return false
	}
	value := unwrapMongooseValue(node)
	if ast.IsNewExpression(value) {
		return isMongooseConstructor(expressionOf(value), typeChecker)
	}
	if ast.IsCallExpression(value) || ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value) {
		return mongooseChainReceiver(value, typeChecker, depth)
	}
	if !ast.IsIdentifier(value) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(value)
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if separateMongooseDeclaration(value, declaration, typeChecker, depth) {
			return true
		}
	}
	return false
}

// UsesSeparateMongooseInstance is usesSeparateMongooseInstance of transaction-context-routing.ts: whether the write or
// the transaction it sits in provably belongs to a non-default Mongoose instance.
func UsesSeparateMongooseInstance(expressions []*ast.Node, typeChecker *checker.Checker) bool {
	for _, expression := range expressions {
		if separateMongooseInstance(expression, typeChecker, 0) {
			return true
		}
	}
	return false
}
