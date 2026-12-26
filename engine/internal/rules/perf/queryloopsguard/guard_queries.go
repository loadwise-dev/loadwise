package queryloopsguard

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionslist"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const guardQueriesRuleID = "guard-query-per-request"

var entryInterfaces = map[string]string{
	"canActivate": "CanActivate",
	"intercept":   "NestInterceptor",
	"use":         "NestMiddleware",
}
var cacheWrapper = jsre.MustCompile(`^(?:wrap|getOrSet|remember|cached|memoize|getOr[A-Z]\w*)$`, "")
var cacheReceiver = jsre.MustCompile(`cache|redis|lru|memo`, "i")
var cacheReads = jskit.NewSet("get", "getAsync", "getItem", "getJson", "peek")
var prismaOperations = jskit.NewSet(
	"findUnique", "findUniqueOrThrow", "findFirst", "findFirstOrThrow", "findMany", "count", "aggregate", "groupBy",
)
var ormReads = jskit.NewSet(
	"find", "findBy", "findByIds", "findOne", "findOneBy", "findOneById", "findOneOrFail", "findOneByOrFail",
	"findAndCount", "findAndCountBy", "count", "countBy", "exists", "existsBy", "getOne", "getMany",
	"getOneOrFail", "getRawOne", "getRawMany", "getCount", "getManyAndCount", "query", "findAll", "findByPk",
	"findAndCountAll", "findById", "countDocuments",
)
var drizzleRoots = jskit.NewSet("select", "selectDistinct", "findFirst", "findMany")
var ormPackage = jsre.MustCompile(`\/node_modules\/(?:typeorm|sequelize|@sequelize\/core|mongoose)\/`, "")
var drizzlePackage = jsre.MustCompile(`\/node_modules\/drizzle-orm\/`, "")
var pgReceivers = []string{"Pool", "Client", "ClientBase", "PoolClient"}

var skippedDirectories = jskit.NewSet("node_modules", "dist", "build", "coverage", "out")
var sourceFilePattern = jsre.MustCompile(`\.[cm]?[jt]s$`, "")

const maxScannedFiles = 20000
const maxLocalCallbackHops = 6

var guardIdentifier = jsre.MustCompile(`[A-Za-z_$][\w$]*`, "g")
var registrationHint = jsre.MustCompile(`APP_(?:GUARD|INTERCEPTOR)|useGlobal|forRoutes|@Use(?:Guards|Interceptors)`, "")
var globalProviderOrders = []*jsre.Regexp{
	jsre.MustCompile(`\bAPP_(?:GUARD|INTERCEPTOR)\b[^{}]{0,60}?\buse(?:Class|Existing)\s*:\s*([A-Za-z_$][\w$]*)`, "g"),
	jsre.MustCompile(`\buse(?:Class|Existing)\s*:\s*([A-Za-z_$][\w$]*)[^{}]{0,60}?\bprovide\s*:\s*APP_(?:GUARD|INTERCEPTOR)\b`, "g"),
}
var globalUseMethods = jskit.NewSet("useGlobalGuards", "useGlobalInterceptors")
var middlewareAllRoutes = jsre.MustCompile(`\.apply\s*\(([^)]*)\)\s*(?:\.exclude\s*\([^)]*\)\s*)?\.forRoutes\s*\(\s*(?:(['"`+"`"+`])(?:\/?\*|\(\.\*\)|\/?\*path)\2|\{\s*path\s*:\s*(['"`+"`"+`])(?:\/?\*|\(\.\*\))\3)`, "g")
var controllerDecorator = jsre.MustCompile(`@Use(?:Guards|Interceptors)\s*\(([^)]*)\)\s*(?:@[\w.]+(?:\s*\([^)]*\))?\s*)*(?:export\s+)?(?:default\s+)?(?:abstract\s+)?class\b`, "g")

// A guard or interceptor is applied to every route ('global') or to the routes of one controller.
type registrationScope string

const (
	globalScope     registrationScope = "global"
	controllerScope registrationScope = "controller"
)

type registrations map[registrationScope]*jskit.Set[string]

type entryCallSite struct {
	call  *ast.Node
	entry *ast.Node
}

type heritage struct {
	implemented  *jskit.Set[string]
	extendsClass bool
}

var registrationScopes = []registrationScope{globalScope, controllerScope}

// A watch refresh builds a new program after any edit, which may add or remove a registration in another file.
var projectScansByProgram = rule.NewKey[map[string]registrations]("R-perf-query-loops-guard.projectScansByProgram")
var fileScans = rule.NewKey[map[*ast.SourceFile]registrations]("R-perf-query-loops-guard.fileScans")

func emptyRegistrations() registrations {
	return registrations{globalScope: jskit.NewSet[string](), controllerScope: jskit.NewSet[string]()}
}

func addNames(registrations registrations, text string, scope registrationScope) {
	for _, match := range guardIdentifier.All(text) {
		registrations[scope].Add(match.Groups[0])
	}
}

func scanGlobalCalls(source *ast.SourceFile, registrations registrations) {
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			access := tsx.Unreparse(node.Expression())
			if ast.IsPropertyAccessExpression(access) && globalUseMethods.Has(access.Name().Text()) {
				for _, argument := range tsx.Arguments(node) {
					addNames(registrations, tsx.Text(source, argument), globalScope)
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(source.AsNode())
}

func scanText(text string, source *ast.SourceFile) registrations {
	registrations := emptyRegistrations()
	if !registrationHint.Test(text) {
		return registrations
	}
	for _, pattern := range globalProviderOrders {
		for _, match := range pattern.All(text) {
			registrations[globalScope].Add(match.Groups[1])
		}
	}
	if strings.Contains(text, "useGlobal") {
		if source == nil {
			source = parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/bootstrap.ts", Path: "/bootstrap.ts"}, text, core.ScriptKindTS)
		}
		scanGlobalCalls(source, registrations)
	}
	for _, match := range middlewareAllRoutes.All(text) {
		addNames(registrations, match.Groups[1], globalScope)
	}
	for _, match := range controllerDecorator.All(text) {
		addNames(registrations, match.Groups[1], controllerScope)
	}
	return registrations
}

func scanSourceFile(sourceFile *ast.SourceFile, program *rule.Program) registrations {
	scans := fileScans.InProgram(program, func() map[*ast.SourceFile]registrations { return make(map[*ast.SourceFile]registrations) })
	if known := scans[sourceFile]; known != nil {
		return known
	}
	scanned := scanText(sourceFile.Text(), sourceFile)
	scans[sourceFile] = scanned
	return scanned
}

func projectRoot(fileSystem vfs.FS, fileName string) string {
	return schema.FindProjectRoot(fileSystem, fileName)
}

func mergeRegistrations(target, source registrations) {
	for _, scope := range registrationScopes {
		for _, name := range source[scope].Values() {
			target[scope].Add(name)
		}
	}
}

// The files the program already parsed, by absolute path, so a scan does not read them from disk a second time.
func programSources(program *rule.Program) map[string]*ast.SourceFile {
	sources := make(map[string]*ast.SourceFile)
	if program.TS != nil {
		for _, file := range program.TS.SourceFiles() {
			sources[tspath.ResolvePath(program.Scan.CurrentDirectory, file.FileName())] = file
		}
	}
	return sources
}

// Registrations in other files come from the project directory; files outside the program are read from disk.
func scanProject(root string, context *rule.Context) registrations {
	knownSources := programSources(context.Program)
	registrations := emptyRegistrations()
	pending := []string{root}
	scanned := 0
	for len(pending) > 0 {
		directory := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		noteUnreadable(context.Program, directory, system.ListingFailure(context.FS(), directory))
		entries := context.FS().GetAccessibleEntries(directory)
		// Node Dirent.isDirectory() is false for symbolic links.
		// The filesystem may share this slice. Detach only on the first symlink.
		files := slices.Clip(entries.Files)
		for _, name := range entries.Directories {
			if _, symlink := entries.Symlinks[name]; symlink {
				files = append(files, name)
			} else if !skippedDirectories.Has(name) && !strings.HasPrefix(name, ".") {
				pending = append(pending, tspath.CombinePaths(directory, name))
			}
		}
		for _, name := range files {
			if !sourceFilePattern.Test(name) || strings.HasSuffix(name, ".d.ts") {
				continue
			}
			filename := tspath.CombinePaths(directory, name)
			if source := knownSources[filename]; source != nil {
				mergeRegistrations(registrations, scanSourceFile(source, context.Program))
			} else if text, code := rule.ReadFileOrFailure(context.FS(), filename); code == "" {
				mergeRegistrations(registrations, scanText(text, nil))
			} else {
				noteUnreadable(context.Program, filename, code)
			}
			scanned++
			if scanned == maxScannedFiles {
				return registrations
			}
		}
	}
	return registrations
}

// noteUnreadable says that a file or directory with registrations went unread; an empty code is a successful read.
func noteUnreadable(program *rule.Program, location string, code string) {
	if code != "" {
		coveragenotes.NoteUnreadable(program, coveragenotes.UnreadableNote{
			Code: code, Location: filepath.FromSlash(location), Consequence: "guards registered there were not seen",
		})
	}
}

// The analyzed file's own text comes from the compiler, so virtual sources count.
func registrationScopeOf(className string, sourceFile *ast.SourceFile, context *rule.Context) registrationScope {
	root := projectRoot(context.FS(), sourceFile.FileName())
	projectScans := projectScansByProgram.InProgram(context.Program, func() map[string]registrations { return make(map[string]registrations) })
	project := projectScans[root]
	if project == nil {
		project = scanProject(root, context)
		projectScans[root] = project
	}
	own := scanSourceFile(sourceFile, context.Program)
	for _, scope := range registrationScopes {
		if own[scope].Has(className) || project[scope].Has(className) {
			return scope
		}
	}
	return ""
}

func declaredFiles(symbol *ast.Symbol) []string {
	if symbol == nil {
		return nil
	}
	files := make([]string, 0, len(symbol.Declarations))
	for _, declaration := range symbol.Declarations {
		files = append(files, system.NormalizeSlashes(ast.GetSourceFileOfNode(declaration).FileName()))
	}
	return files
}

var guardPackageType = rule.NewKey[func(*ast.Node, []string, []string) bool]("R-perf-query-loops-guard.guardPackageType")

func isDatabaseQuery(call *ast.Node, context *model.PerformanceRuleContext) bool {
	access := ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(access) {
		return collectionslist.IsLibraryQuery(call, context.Context)
	}
	name := access.Name()
	if prismaOperations.Has(name.Text()) {
		if modelName, _ := ormprisma.PrismaModelName(context.FS(), name, context.Checker); modelName != "" {
			return true
		}
	}
	files := declaredFiles(context.Checker.GetSymbolAtLocation(name))
	if ormReads.Has(name.Text()) && len(files) > 0 && !slices.ContainsFunc(files, func(file string) bool { return !ormPackage.Test(file) }) {
		return true
	}
	if name.Text() == "query" {
		isPackageType := guardPackageType.InFile(context.Context, func() func(*ast.Node, []string, []string) bool {
			return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
		})
		if isPackageType(tsx.Unreparse(access.Expression()), requestnode.PG_PACKAGES, pgReceivers) {
			return true
		}
	}
	if collectionslist.IsLibraryQuery(call, context.Context) {
		return true
	}
	return drizzleRoots.Has(name.Text()) && slices.ContainsFunc(files, drizzlePackage.Test)
}

func heritageNames(classNode *ast.Node) heritage {
	heritage := heritage{implemented: jskit.NewSet[string]()}
	var clauses *ast.NodeList
	if ast.IsClassDeclaration(classNode) {
		clauses = classNode.AsClassDeclaration().HeritageClauses
	} else {
		clauses = classNode.AsClassExpression().HeritageClauses
	}
	if clauses == nil {
		return heritage
	}
	source := ast.GetSourceFileOfNode(classNode)
	for _, node := range clauses.Nodes {
		clause := node.AsHeritageClause()
		if clause.Token == ast.KindExtendsKeyword {
			heritage.extendsClass = true
			continue
		}
		// Native syntax nodes differ in shape, so read the written name rather than the node's fields.
		for _, implemented := range clause.Types.Nodes {
			writtenName, _, _ := strings.Cut(tsx.Text(source, implemented), "<")
			heritage.implemented.Add(jskit.Trim(writtenName[strings.LastIndex(writtenName, ".")+1:]))
		}
	}
	return heritage
}

func isEntryMethod(method, classNode *ast.Node) bool {
	interfaceName := entryInterfaces[tsx.Text(ast.GetSourceFileOfNode(method), method.Name())]
	if interfaceName == "" {
		return false
	}
	heritage := heritageNames(classNode)
	return heritage.implemented.Has(interfaceName) || (heritage.extendsClass && interfaceName == "CanActivate")
}

func insideCacheWrapper(call *ast.Node) bool {
	for node := tsx.Parent(call); node != nil && !ast.IsMethodDeclaration(node); node = tsx.Parent(node) {
		parent := tsx.Parent(node)
		if !ast.IsFunctionLike(node) || parent == nil || !ast.IsCallExpression(parent) {
			continue
		}
		if !slices.ContainsFunc(tsx.Arguments(parent), func(argument *ast.Node) bool { return tsx.Unreparse(argument) == node }) {
			continue
		}
		access := tsx.Unreparse(parent.Expression())
		if ast.IsPropertyAccessExpression(access) && cacheWrapper.Test(access.Name().Text()) {
			return true
		}
	}
	return false
}

func containsCacheRead(node *ast.Node) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(child *ast.Node) {
		if found {
			return
		}
		if ast.IsCallExpression(child) {
			access := tsx.Unreparse(child.Expression())
			if ast.IsPropertyAccessExpression(access) && cacheReads.Has(access.Name().Text()) &&
				cacheReceiver.Test(tsx.Text(ast.GetSourceFileOfNode(access), tsx.Unreparse(access.Expression()))) {
				found = true
				return
			}
		}
		tsx.ForEachChild(child, visit)
	}
	visit(node)
	return found
}

// A cache read in the same method skips or short-circuits the lookup, so most requests never reach the query.
func guardedByCacheRead(node, method *ast.Node) bool {
	names := cacheResultNames(method.Body(), node.Pos())
	child := node
	for parent := tsx.Parent(node); parent != nil && parent != method; child, parent = parent, tsx.Parent(parent) {
		if ast.IsIfStatement(parent) && child != tsx.Unreparse(parent.Expression()) && mentionsCache(tsx.Unreparse(parent.Expression()), names) {
			return true
		}
		if ast.IsBinaryExpression(parent) {
			binary := parent.AsBinaryExpression()
			if tsx.Unreparse(binary.Right) == child && (binary.OperatorToken.Kind == ast.KindQuestionQuestionToken || binary.OperatorToken.Kind == ast.KindBarBarToken) && mentionsCache(tsx.Unreparse(binary.Left), names) {
				return true
			}
		}
		if ast.IsConditionalExpression(parent) {
			condition := tsx.Unreparse(parent.AsConditionalExpression().Condition)
			if child != condition && mentionsCache(condition, names) {
				return true
			}
		}
		if !ast.IsBlock(parent) {
			continue
		}
		statements := tsx.Statements(parent)
		end := slices.Index(statements, child)
		if end < 0 {
			end = max(0, len(statements)-1)
		}
		for _, statement := range statements[:end] {
			if ast.IsIfStatement(statement) && mentionsCache(tsx.Unreparse(statement.Expression()), names) && containsReturn(statement.AsIfStatement().ThenStatement) {
				return true
			}
		}
	}
	return false
}

func hasBody(method *ast.Node) bool { return method.Body() != nil }

func entryCallSites(classNode *ast.Node, helperName string) []entryCallSite {
	var sites []entryCallSite
	for _, member := range classNode.Members() {
		if !ast.IsMethodDeclaration(member) || !hasBody(member) || !isEntryMethod(member, classNode) {
			continue
		}
		var visit func(*ast.Node)
		visit = func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				access := tsx.Unreparse(node.Expression())
				if ast.IsPropertyAccessExpression(access) && tsx.Unreparse(access.Expression()).Kind == ast.KindThisKeyword && access.Name().Text() == helperName {
					sites = append(sites, entryCallSite{call: node, entry: member})
				}
			}
			tsx.ForEachChild(node, visit)
		}
		visit(member.Body())
	}
	return sites
}

// The entry method that runs this query on an uncached path, or undefined.
func uncachedEntry(call, method, classNode *ast.Node) *ast.Node {
	if guardedByCacheRead(call, method) {
		return nil
	}
	if isEntryMethod(method, classNode) {
		return method
	}
	if !ast.IsIdentifier(method.Name()) {
		return nil
	}
	for _, candidate := range entryCallSites(classNode, method.Name().Text()) {
		if !insideCacheWrapper(candidate.call) && !guardedByCacheRead(candidate.call, candidate.entry) {
			return candidate.entry
		}
	}
	return nil
}

func containerCallbackTarget(container *ast.Node, name string, checker *checker.Checker) func(*ast.Node) bool {
	value := container
	for ast.IsParenthesizedExpression(tsx.Parent(value)) {
		value = tsx.Parent(value)
	}
	binding := tsx.Parent(value)
	var owner *ast.Symbol
	if ast.IsVariableDeclaration(binding) && tsx.Unreparse(binding.Initializer()) == value && ast.IsIdentifier(binding.Name()) {
		owner = checker.GetSymbolAtLocation(binding.Name())
	}
	return func(callee *ast.Node) bool {
		if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
			return false
		}
		if member, ok := coresyntaxast.StaticMemberName(callee); !ok || member != name {
			return false
		}
		receiver := ast.SkipOuterExpressions(tsx.Unreparse(callee.Expression()), ast.OEKAll)
		return receiver == container || (owner != nil && checker.GetSymbolAtLocation(receiver) == owner)
	}
}

func localCallbackTarget(node *ast.Node, checker *checker.Checker) func(*ast.Node) bool {
	symbolTarget := func(name *ast.Node) func(*ast.Node) bool {
		if name == nil {
			return nil
		}
		symbol := checker.GetSymbolAtLocation(name)
		if symbol == nil {
			return nil
		}
		return func(callee *ast.Node) bool {
			return ast.IsIdentifier(callee) && checker.GetSymbolAtLocation(callee) == symbol
		}
	}
	if ast.IsFunctionDeclaration(node) {
		return symbolTarget(node.Name())
	}
	if !ast.IsArrowFunction(node) && !ast.IsFunctionExpression(node) {
		return nil
	}
	initializer := node
	for ast.IsParenthesizedExpression(tsx.Parent(initializer)) {
		initializer = tsx.Parent(initializer)
	}
	declaration := tsx.Parent(initializer)
	if ast.IsVariableDeclaration(declaration) && tsx.Unreparse(declaration.Initializer()) == initializer && ast.IsIdentifier(declaration.Name()) {
		return symbolTarget(declaration.Name())
	}
	if ast.IsArrayLiteralExpression(declaration) {
		elements := declaration.Elements()
		index := slices.IndexFunc(elements, func(element *ast.Node) bool { return tsx.Unreparse(element) == initializer })
		if index < 0 || slices.ContainsFunc(elements[:index], ast.IsSpreadElement) {
			return func(*ast.Node) bool { return false }
		}
		return containerCallbackTarget(declaration, jskit.NumberToString(float64(index)), checker)
	}
	if !ast.IsPropertyAssignment(declaration) || tsx.Unreparse(declaration.Initializer()) != initializer {
		return nil
	}
	object := tsx.Parent(declaration)
	name, _ := coresyntaxast.StaticPropertyName(declaration.Name(), nil)
	if name == "" || !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	property, _ := coresyntaxast.EffectiveProperty(object, name, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property != declaration {
		return func(*ast.Node) bool { return false }
	}
	return containerCallbackTarget(object, name, checker)
}

func collectDirectCalls(body *ast.Node) []*ast.Node {
	var calls []*ast.Node
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			calls = append(calls, node)
		}
		if !ast.IsFunctionLike(node) {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(body)
	return calls
}

type localCallbackEntry struct {
	node   *ast.Node
	body   *ast.Node
	target func(*ast.Node) bool
}

func callbackBody(node *ast.Node) *ast.Node {
	if ast.IsArrowFunction(node) || ast.IsFunctionExpression(node) || ast.IsFunctionDeclaration(node) {
		return tsx.Unreparse(node.Body())
	}
	return nil
}

func collectLocalCallbacks(body *ast.Node, checker *checker.Checker) []localCallbackEntry {
	var entries []localCallbackEntry
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if target := localCallbackTarget(node, checker); target != nil {
			entries = append(entries, localCallbackEntry{node: node, body: callbackBody(node), target: target})
		}
		tsx.ForEachChild(node, visit)
	}
	tsx.ForEachChild(body, visit)
	return entries
}

func markInvokedTargets(expression *ast.Node, callbacks []localCallbackEntry, reached map[*ast.Node]bool, nextFrontier *[]*ast.Node) {
	value := ast.SkipOuterExpressions(tsx.Unreparse(expression), ast.OEKAll)
	for _, entry := range callbacks {
		if reached[entry.node] || !entry.target(value) {
			continue
		}
		reached[entry.node] = true
		if entry.body != nil {
			*nextFrontier = append(*nextFrontier, entry.body)
		}
	}
}

func markReachedCallbacks(body *ast.Node, callbacks []localCallbackEntry, reached map[*ast.Node]bool, nextFrontier *[]*ast.Node, checker *checker.Checker) {
	for _, candidate := range collectDirectCalls(body) {
		markInvokedTargets(candidate.Expression(), callbacks, reached, nextFrontier)
		if arguments := tsx.Arguments(candidate); len(arguments) > 0 && collectionslist.InvokesPromiseCallback(candidate, checker) {
			markInvokedTargets(arguments[0], callbacks, reached, nextFrontier)
		}
	}
}

var callbackReachability = rule.NewKey[map[*ast.Node]map[*ast.Node]bool]("R-perf-query-loops-guard.callbackReachability")

func reachedCallbacks(body *ast.Node, checker *checker.Checker) map[*ast.Node]bool {
	cache := callbackReachability.InProgram(rule.ProgramOfChecker(checker), func() map[*ast.Node]map[*ast.Node]bool { return make(map[*ast.Node]map[*ast.Node]bool) })
	if cached := cache[body]; cached != nil {
		return cached
	}
	callbacks := collectLocalCallbacks(body, checker)
	reached := make(map[*ast.Node]bool)
	frontier := []*ast.Node{body}
	for depth := 0; depth < maxLocalCallbackHops && len(frontier) > 0; depth++ {
		var nextFrontier []*ast.Node
		for _, body := range frontier {
			markReachedCallbacks(body, callbacks, reached, &nextFrontier, checker)
		}
		frontier = nextFrontier
	}
	cache[body] = reached
	return reached
}

func InsideUnusedLocalFunction(call *ast.Node, method *ast.Node, checker *checker.Checker) bool {
	if method.Body() == nil {
		return false
	}
	reached := reachedCallbacks(tsx.Unreparse(method.Body()), checker)
	for node := tsx.Parent(call); node != nil && node != method; node = tsx.Parent(node) {
		if localCallbackTarget(node, checker) != nil && !reached[node] {
			return true
		}
	}
	return false
}

func Check(call *ast.Node, context *model.PerformanceRuleContext) {
	access := ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll)
	location := access
	if ast.IsPropertyAccessExpression(access) {
		location = access.Name()
		name := location.Text()
		if !prismaOperations.Has(name) && !ormReads.Has(name) && !drizzleRoots.Has(name) && !collectionslist.LIBRARY_QUERY_NAMES[name] {
			return
		}
	} else {
		arguments := tsx.Arguments(call)
		if !ast.IsIdentifier(access) || len(arguments) != 1 || !ast.IsStringLiteralLike(tsx.Unreparse(arguments[0])) {
			return
		}
	}
	method := tsx.FindAncestor(tsx.Parent(call), func(node *ast.Node) bool { return ast.IsMethodDeclaration(node) || ast.IsClassLike(node) })
	if method == nil || !ast.IsMethodDeclaration(method) || !hasBody(method) || !ast.IsClassLike(tsx.Parent(method)) {
		return
	}
	classNode := tsx.Parent(method)
	source := ast.GetSourceFileOfNode(call)
	if classNode.Name() == nil || !slices.ContainsFunc(classNode.Members(), func(member *ast.Node) bool {
		return ast.IsMethodDeclaration(member) && entryInterfaces[tsx.Text(source, member.Name())] != ""
	}) {
		return
	}
	if insideCacheWrapper(call) || InsideUnusedLocalFunction(call, method, context.Checker) {
		return
	}
	entry := uncachedEntry(call, method, classNode)
	if entry == nil {
		return
	}
	// The registration scan can walk the project directory, so it waits until the call is a query.
	if !isDatabaseQuery(call, context) {
		return
	}
	className := classNode.Name().Text()
	scope := registrationScopeOf(className, source, context.Context)
	if scope == "" {
		return
	}
	registration := "is applied to a controller class through a decorator"
	if scope == globalScope {
		registration = "is registered globally"
	}
	context.Report(location, guardQueriesRuleID,
		"This query runs in `"+className+"."+tsx.Text(source, entry.Name())+"()` before every handler, and `"+className+"` "+registration+", so each request pays a database round trip and row hydration. Cache the lookup (in-memory LRU or Redis) keyed by id with a short TTL and explicit invalidation on change (for example a tokenVersion bump), or carry the needed claims in the token; without invalidation, revocation waits for the TTL.",
		"", nil)
}

func cacheResultNames(body *ast.Node, beforePosition int) map[string]bool {
	names := make(map[string]bool)
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if node.Pos() >= beforePosition {
			return
		}
		if ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()) && node.Initializer() != nil && containsCacheRead(tsx.Unreparse(node.Initializer())) {
			names[node.Name().Text()] = true
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	return names
}

func mentionsCache(expression *ast.Node, names map[string]bool) bool {
	if containsCacheRead(expression) {
		return true
	}
	mentioned := false
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if mentioned {
			return
		}
		if ast.IsIdentifier(node) && names[node.Text()] {
			mentioned = true
		} else {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(expression)
	return mentioned
}

func containsReturn(node *ast.Node) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(child *ast.Node) {
		if found {
			return
		}
		if ast.IsReturnStatement(child) {
			found = true
		} else if !ast.IsFunctionLike(child) {
			tsx.ForEachChild(child, visit)
		}
	}
	visit(node)
	return found
}
