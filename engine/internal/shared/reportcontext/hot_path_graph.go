package reportcontext

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// This file is lib/shared/analysis/hot-path-graph.ts: the hot-path rank of a finding from its path and the call graph
// around it.

const (
	maxCallHops = 3
	// A name defined in many files (`get`, `save`) cannot be traced cheaply or reliably, so it stays unknown.
	maxCallerFiles = 25
	maxCallSites   = 20
)

var (
	scriptPathPattern     = regexp.MustCompile(`(?i)[\\/](?:scripts?|seeds?|seeders?|migrations?|migrate|commands|bin)[\\/]`)
	backgroundPathPattern = regexp.MustCompile(`(?i)(?:[\\/](?:cron|jobs?|workers?|queues?|processors?|consumers?|schedulers?)[\\/])|(?:[.-](?:cron|job|worker|processor|consumer|scheduler)\.[cm]?[jt]sx?$)`)
	nodeModulesPattern    = regexp.MustCompile(`(?i)[\\/]node_modules[\\/]`)
)

var backgroundDecorators = setOf("Cron", "Interval", "Timeout", "OnEvent", "Process", "Processor", "EventPattern",
	"MessagePattern", "SqsMessageHandler", "RabbitSubscribe")

// backgroundRegistrations are the callbacks registered with one of these run on a schedule or per queued job.
var backgroundRegistrations = []struct{ method, receiver *regexp.Regexp }{
	{regexp.MustCompile(`^(?:schedule|scheduleJob)$`), regexp.MustCompile(`(?i)cron|schedule`)},
	{regexp.MustCompile(`^define$`), regexp.MustCompile(`(?i)agenda`)},
	{regexp.MustCompile(`^process$`), regexp.MustCompile(`(?i)queue`)},
	{regexp.MustCompile(`^consume$`), regexp.MustCompile(`(?i)channel`)},
}

var backgroundConstructors = setOf("Worker", "CronJob")

// hotPath is HotPath of lib/shared/types.ts: `{ rank, reason }`.
type hotPath struct {
	rank   string
	reason string
}

func (path hotPath) object() *rule.Object {
	return rule.NewObject().Set("rank", path.rank).Set("reason", path.reason)
}

// sourceCache holds what the TypeScript engine keeps in WeakMaps keyed by source file, for one program.
type sourceCache struct {
	file *ast.SourceFile

	nest         *nestImports
	modules      []string
	modulesKnown bool
	fastify      fastifyBindings
	handlers     map[*ast.Node]bool

	pathRank      *hotPath
	pathRankKnown bool
	callSites     map[string][]*ast.Node
	callNames     map[string]bool
}

// callerSearch is CallerSearch of hot-path-graph.ts.
type callerSearch struct {
	calls []*ast.Node
	// complete is false when the name was too common, call sites were capped, or a same-named call did not resolve.
	complete bool
}

// hotPathState is the module-level state of hot-path-graph.ts and request-handlers.ts for one program.
type hotPathState struct {
	sources        map[*ast.SourceFile]*sourceCache
	projectSources []*ast.SourceFile
	hasSources     bool
	callerIndex    map[string][]*ast.SourceFile
	callers        map[*ast.Node]callerSearch
	nodeRanks      map[*ast.Node]hotPath
}

var hotPathStateKey = rule.NewKey[*hotPathState]("reportcontext.hot-path")

func newHotPathState() *hotPathState {
	return &hotPathState{
		sources:   map[*ast.SourceFile]*sourceCache{},
		callers:   map[*ast.Node]callerSearch{},
		nodeRanks: map[*ast.Node]hotPath{},
	}
}

func hotPathStateOf(context *rule.Context) *hotPathState {
	if context.Program == nil {
		return newHotPathState()
	}
	return hotPathStateKey.InProgram(context.Program, newHotPathState)
}

func (state *hotPathState) sourceOf(file *ast.SourceFile) *sourceCache {
	source, known := state.sources[file]
	if !known {
		source = &sourceCache{file: file, handlers: map[*ast.Node]bool{}}
		state.sources[file] = source
	}
	return source
}

func (state *hotPathState) sourceOfNode(node *ast.Node) *sourceCache {
	return state.sourceOf(ast.GetSourceFileOfNode(node))
}

// pathRank is pathRank of hot-path-graph.ts: what the file's location says; the second result is false for none.
func (state *hotPathState) pathRank(context *rule.Context, source *sourceCache) (hotPath, bool) {
	if !source.pathRankKnown {
		file := source.file.FileName()
		var rank *hotPath
		switch {
		case IsTestSourceIn(context, file):
			rank = &hotPath{"test", "test source"}
		case isSeedSource(context, file) || scriptPathPattern.MatchString(file):
			rank = &hotPath{"script", "script, seed or migration source"}
		case backgroundPathPattern.MatchString(file):
			rank = &hotPath{"background", "job, worker or queue source"}
		}
		source.pathRank, source.pathRankKnown = rank, true
	}
	if source.pathRank == nil {
		return hotPath{}, false
	}
	return *source.pathRank, true
}

// decoratorNames is decoratorNames of hot-path-graph.ts.
func decoratorNames(node *ast.Node) []string {
	modifiers := node.Modifiers()
	if modifiers == nil {
		return nil
	}
	var names []string
	for _, modifier := range modifiers.Nodes {
		if modifier.Kind != ast.KindDecorator {
			continue
		}
		expression := modifier.Expression()
		if expression.Kind == ast.KindCallExpression {
			expression = expression.Expression()
		}
		if expression.Kind == ast.KindIdentifier {
			names = append(names, expression.Text())
		}
	}
	return names
}

// registersBackgroundWork is registersBackgroundWork of hot-path-graph.ts.
func registersBackgroundWork(call *ast.Node) bool {
	if call.Kind == ast.KindNewExpression {
		return call.Expression().Kind == ast.KindIdentifier && backgroundConstructors[call.Expression().Text()]
	}
	if call.Kind != ast.KindCallExpression {
		return false
	}
	method, receiver := calleeNames(call)
	for _, registration := range backgroundRegistrations {
		if registration.method.MatchString(method) && registration.receiver.MatchString(receiver) {
			return true
		}
	}
	return false
}

// calleeNames is calleeNames of hot-path-graph.ts, with "" for a missing part.
func calleeNames(call *ast.Node) (method string, receiverName string) {
	callee := skipOuterExpressions(call.Expression())
	if callee.Kind == ast.KindIdentifier {
		return callee.Text(), ""
	}
	if callee.Kind != ast.KindPropertyAccessExpression {
		return "", ""
	}
	receiver := skipOuterExpressions(callee.Expression())
	switch receiver.Kind {
	case ast.KindIdentifier:
		receiverName = receiver.Text()
	case ast.KindPropertyAccessExpression:
		receiverName = receiver.Name().Text()
	}
	return callee.Name().Text(), receiverName
}

// isBackgroundEntry is isBackgroundEntry of hot-path-graph.ts.
func isBackgroundEntry(node *ast.Node) bool {
	if node.Kind == ast.KindMethodDeclaration || node.Kind == ast.KindClassDeclaration {
		for _, name := range decoratorNames(node) {
			if backgroundDecorators[name] {
				return true
			}
		}
		return false
	}
	if node.Kind != ast.KindFunctionExpression && node.Kind != ast.KindArrowFunction {
		return false
	}
	return (node.Parent.Kind == ast.KindCallExpression || node.Parent.Kind == ast.KindNewExpression) &&
		registersBackgroundWork(node.Parent)
}

// declarationOf is declarationOf of hot-path-graph.ts: the named declaration that holds a function, or nil.
func declarationOf(functionNode *ast.Node) *ast.Node {
	if functionNode.Kind == ast.KindFunctionDeclaration || functionNode.Kind == ast.KindMethodDeclaration {
		if functionNode.Name() != nil {
			return functionNode
		}
		return nil
	}
	variable := functionNode.Parent
	if variable != nil && variable.Kind == ast.KindVariableDeclaration && variable.Name().Kind == ast.KindIdentifier {
		return variable
	}
	return nil
}

// directRank is directRank of hot-path-graph.ts: what the code around the node directly is, a request handler or a
// background entry, innermost ancestor first.
func (state *hotPathState) directRank(node *ast.Node) (hotPath, bool) {
	source := state.sourceOfNode(node)
	var background *hotPath
	for current := node.Parent; current != nil; current = current.Parent {
		if isRequestHandler(source, current) {
			return hotPath{"request", "inside a request handler"}, true
		}
		if background == nil && isBackgroundEntry(current) {
			background = &hotPath{"background", "scheduled or queue job"}
		}
	}
	if background == nil {
		return hotPath{}, false
	}
	return *background, true
}

// nearestNamedFunction is nearestNamedFunction of hot-path-graph.ts.
func nearestNamedFunction(node *ast.Node) *ast.Node {
	for current := node.Parent; current != nil; current = current.Parent {
		if ast.IsFunctionLike(current) && declarationOf(current) != nil {
			return current
		}
	}
	return nil
}

// projectSourcesOf is projectSources of lib/shared/analysis/sibling-configs.ts: the program's non-declaration, non-test files
// outside node_modules, in program order.
func (state *hotPathState) projectSourcesOf(context *rule.Context) []*ast.SourceFile {
	if !state.hasSources {
		for _, file := range context.Program.TS.GetSourceFiles() {
			if !file.IsDeclarationFile && !nodeModulesPattern.MatchString(file.FileName()) &&
				!IsTestSourceIn(context, file.FileName()) {
				state.projectSources = append(state.projectSources, file)
			}
		}
		state.hasSources = true
	}
	return state.projectSources
}

// callerIndexOf is callerIndex of hot-path-graph.ts: the files whose text calls a name, built the first time a finding
// needs it.
func (state *hotPathState) callerIndexOf(context *rule.Context) map[string][]*ast.SourceFile {
	if state.callerIndex != nil {
		return state.callerIndex
	}
	filesByName := map[string][]*ast.SourceFile{}
	for _, file := range state.projectSourcesOf(context) {
		source := state.sourceOf(file)
		if source.callNames == nil {
			source.callNames = callNames(file.Text())
		}
		for name := range source.callNames {
			filesByName[name] = append(filesByName[name], file)
		}
	}
	state.callerIndex = filesByName
	return filesByName
}

// calleeNameNode is calleeNameNode of hot-path-graph.ts: the identifier or member name a call names, or nil.
func calleeNameNode(call *ast.Node) *ast.Node {
	callee := skipOuterExpressions(call.Expression())
	if callee.Kind == ast.KindIdentifier {
		return callee
	}
	if callee.Kind == ast.KindPropertyAccessExpression {
		return callee.Name()
	}
	return nil
}

// callSitesOf is callSites of hot-path-graph.ts: every call in the file keyed by callee name, so a file is walked once
// however many names ask about it.
func (state *hotPathState) callSitesOf(file *ast.SourceFile) map[string][]*ast.Node {
	source := state.sourceOf(file)
	if source.callSites != nil {
		return source.callSites
	}
	byName := map[string][]*ast.Node{}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if node.Kind != ast.KindCallExpression {
			return
		}
		if nameNode := calleeNameNode(node); nameNode != nil && nameNode.Text() != "" {
			byName[nameNode.Text()] = append(byName[nameNode.Text()], node)
		}
	})
	source.callSites = byName
	return byName
}

// findCallers is findCallers of hot-path-graph.ts without the sibling-config search.
func (state *hotPathState) findCallers(context *rule.Context, functionNode *ast.Node) callerSearch {
	if known, ok := state.callers[functionNode]; ok {
		return known
	}
	search := state.searchCallers(context, functionNode)
	state.callers[functionNode] = search
	return search
}

// declarationName is `'text' in nameNode ? nameNode.text : undefined` of searchCallers.
func declarationName(declaration *ast.Node) (string, bool) {
	name := declaration.Name()
	switch name.Kind {
	case ast.KindIdentifier, ast.KindPrivateIdentifier, ast.KindStringLiteral, ast.KindNumericLiteral,
		ast.KindNoSubstitutionTemplateLiteral:
		return name.Text(), true
	}
	return "", false
}

// searchCallers is searchCallers of hot-path-graph.ts for the in-program search (crossConfig false).
// TODO(port): lib/shared/analysis/sibling-configs.ts — the cross-config search that allProjectCallers asks for needs
// the sibling programs of other tsconfig files; hotPathOf never asks for it.
func (state *hotPathState) searchCallers(context *rule.Context, functionNode *ast.Node) callerSearch {
	declaration := declarationOf(functionNode)
	if declaration == nil {
		return callerSearch{complete: false}
	}
	name, hasName := declarationName(declaration)
	if !hasName {
		return callerSearch{complete: false}
	}
	inProgramFiles := state.callerIndexOf(context)[name]
	if len(inProgramFiles) == 0 {
		return callerSearch{complete: true}
	}
	if len(inProgramFiles) > maxCallerFiles {
		return callerSearch{complete: false}
	}
	var local []*ast.Node
	capped := false
	for _, file := range inProgramFiles {
		for _, site := range state.callSitesOf(file)[name] {
			if len(local) >= maxCallSites {
				capped = true
				break
			}
			local = append(local, site)
		}
		if capped {
			break
		}
	}
	unresolved := false
	for _, call := range local {
		if !resolvesCallee(context, call) {
			unresolved = true
			break
		}
	}
	var calls []*ast.Node
	for _, call := range local {
		if callsDeclaration(context, call, declaration) {
			calls = append(calls, call)
		}
	}
	return callerSearch{calls: calls, complete: !capped && !unresolved}
}

func resolvesCallee(context *rule.Context, call *ast.Node) bool {
	nameNode := calleeNameNode(call)
	if nameNode == nil {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(nameNode)
	return symbol != nil && len(symbol.Declarations) > 0
}

// sameFile compares file names as fileKey of lib/shared/system/file-key.ts does: Windows paths compare without regard
// to case.
func sameFile(context *rule.Context, left string, right string) bool {
	if context.FS().UseCaseSensitiveFileNames() {
		return left == right
	}
	return strings.EqualFold(left, right)
}

// sameDeclaration is sameDeclaration of hot-path-graph.ts.
func sameDeclaration(context *rule.Context, candidate *ast.Node, target *ast.Node) bool {
	if candidate == target {
		return true
	}
	return sameFile(context, ast.GetSourceFileOfNode(candidate).FileName(), ast.GetSourceFileOfNode(target).FileName()) &&
		candidate.Pos() == target.Pos() && candidate.End() == target.End()
}

// callsDeclaration is callsDeclaration of hot-path-graph.ts.
func callsDeclaration(context *rule.Context, call *ast.Node, declaration *ast.Node) bool {
	nameNode := calleeNameNode(call)
	if nameNode == nil {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(nameNode)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = context.Checker.GetAliasedSymbol(symbol)
	}
	if symbol != nil {
		for _, candidate := range symbol.Declarations {
			if sameDeclaration(context, candidate, declaration) {
				return true
			}
		}
	}
	return matchesCommonJsRequire(context, nameNode, declaration)
}

var moduleResolutionExtensions = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}

// resolveRequirePath is resolveRequirePath of hot-path-graph.ts: the file a relative require names, or "".
func resolveRequirePath(context *rule.Context, fromFile string, specifier string) string {
	if !strings.HasPrefix(specifier, ".") {
		return ""
	}
	base := resolvePath(parentDirectory(fromFile), specifier)
	candidates := []string{base}
	for _, extension := range moduleResolutionExtensions {
		candidates = append(candidates, base+extension)
	}
	for _, extension := range moduleResolutionExtensions {
		candidates = append(candidates, joinPath(base, "index"+extension))
	}
	for _, candidate := range candidates {
		if context.FS().FileExists(candidate) {
			return candidate
		}
	}
	return ""
}

// matchesCommonJsRequire is matchesCommonJsRequire of hot-path-graph.ts: `const { f } = require('./x')` binds the
// declaration.
func matchesCommonJsRequire(context *rule.Context, nameNode *ast.Node, declaration *ast.Node) bool {
	symbol := context.Checker.GetSymbolAtLocation(nameNode)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	binding := symbol.Declarations[0]
	if binding.Kind != ast.KindBindingElement || binding.Parent.Kind != ast.KindObjectBindingPattern {
		return false
	}
	variable := binding.Parent.Parent
	if variable.Kind != ast.KindVariableDeclaration || variable.Initializer() == nil {
		return false
	}
	initializer := skipOuterExpressions(variable.Initializer())
	if initializer.Kind != ast.KindCallExpression || !isIdentifierNamed(initializer.Expression(), "require") {
		return false
	}
	arguments := callArguments(initializer)
	if len(arguments) != 1 || !isStringLike(arguments[0]) {
		return false
	}
	valueType := context.Checker.GetTypeAtLocation(nameNode)
	if typeSymbol := valueType.Symbol(); typeSymbol != nil {
		for _, candidate := range typeSymbol.Declarations {
			if sameDeclaration(context, candidate, declaration) {
				return true
			}
		}
	}
	for _, signature := range context.Checker.GetCallSignatures(valueType) {
		if signatureDeclaration := signature.Declaration(); signatureDeclaration != nil &&
			sameDeclaration(context, signatureDeclaration, declaration) {
			return true
		}
	}
	// However the file exports the name (`export function`, `export { f }`, `module.exports`), a same-named binding
	// required from the declaring file is that function.
	if binding.AsBindingElement().PropertyName != nil {
		return false
	}
	resolved := resolveRequirePath(context, ast.GetSourceFileOfNode(nameNode).FileName(), arguments[0].Text())
	return resolved != "" && sameFile(context, resolved, ast.GetSourceFileOfNode(declaration).FileName())
}

// reachableRank is reachableRank of hot-path-graph.ts: request when a project function is called, within a few hops,
// from a request handler; otherwise background when a job calls it.
func (state *hotPathState) reachableRank(context *rule.Context, functionNode *ast.Node) (hotPath, bool) {
	type pendingFunction struct {
		declaration *ast.Node
		hops        int
	}
	// Visit callers in distance order so a longer route cannot consume a shared caller's hop budget.
	pending := []pendingFunction{{functionNode, 1}}
	visited := map[*ast.Node]bool{functionNode: true}
	var best *hotPath
	for index := 0; index < len(pending); index++ {
		declaration, hops := pending[index].declaration, pending[index].hops
		for _, call := range state.findCallers(context, declaration).calls {
			direct, hasDirect := state.directRank(call)
			if hasDirect && direct.rank == "request" {
				if hops == 1 {
					return hotPath{"request", "called from a request handler"}, true
				}
				return hotPath{"request", "reachable from a request handler in " + strconv.Itoa(hops) + " calls"}, true
			}
			if hasDirect && best == nil {
				best = &hotPath{"background", "called from a background job"}
			}
			if hasDirect || hops >= maxCallHops {
				continue
			}
			caller := nearestNamedFunction(call)
			if caller == nil || visited[caller] {
				continue
			}
			visited[caller] = true
			pending = append(pending, pendingFunction{caller, hops + 1})
		}
	}
	if best == nil {
		return hotPath{}, false
	}
	return *best, true
}

func unknownPath() hotPath {
	return hotPath{"unknown", "no request or job entry found"}
}

// classify is classify of hot-path-graph.ts.
func (state *hotPathState) classify(context *rule.Context, node *ast.Node) hotPath {
	source := state.sourceOfNode(node)
	byPath, hasPath := state.pathRank(context, source)
	if hasPath && byPath.rank != "background" {
		return byPath
	}
	if direct, found := state.directRank(node); found {
		return direct
	}
	if hasPath {
		return byPath
	}
	owner := nearestNamedFunction(node)
	if owner == nil {
		return unknownPath()
	}
	if known, ok := state.nodeRanks[owner]; ok {
		return known
	}
	ranked, found := state.reachableRank(context, owner)
	if !found {
		ranked = unknownPath()
	}
	state.nodeRanks[owner] = ranked
	return ranked
}

// HotPathOf is hotPathOf(node, program) of lib/shared/analysis/hot-path-graph.ts: a `{ rank, reason }` object. It
// never fails: an unresolvable program or node means "unknown", not a failed scan.
func HotPathOf(context *rule.Context, node *ast.Node) (result any) {
	defer func() {
		if recover() != nil {
			result = hotPath{"unknown", "call graph unavailable"}.object()
		}
	}()
	return hotPathStateOf(context).classify(context, node).object()
}
