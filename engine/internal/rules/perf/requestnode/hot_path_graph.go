// Port of lib/shared/analysis/hot-path-graph.ts.
package requestnode

import (
	stdcontext "context"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	maxCallHops = 3
	// A name defined in many files (`get`, `save`) cannot be traced cheaply or reliably, so it stays unknown.
	maxCallerFiles = 25
	maxCallSites   = 20
)

var (
	scriptPathPattern     = jsre.MustCompile(`[\\/](?:scripts?|seeds?|seeders?|migrations?|migrate|commands|bin)[\\/]`, "i")
	backgroundPathPattern = jsre.MustCompile(`(?:[\\/](?:cron|jobs?|workers?|queues?|processors?|consumers?|schedulers?)[\\/])|(?:[.-](?:cron|job|worker|processor|consumer|scheduler)\.[cm]?[jt]sx?$)`, "i")
)

var backgroundDecorators = jskit.NewSet("Cron", "Interval", "Timeout", "OnEvent", "Process", "Processor", "EventPattern",
	"MessagePattern", "SqsMessageHandler", "RabbitSubscribe")

// backgroundRegistrations are the callbacks registered with one of these run on a schedule or per queued job.
var backgroundRegistrations = []struct{ method, receiver *jsre.Regexp }{
	{jsre.MustCompile(`^(?:schedule|scheduleJob)$`, ""), jsre.MustCompile(`cron|schedule`, "i")},
	{jsre.MustCompile(`^define$`, ""), jsre.MustCompile(`agenda`, "i")},
	{jsre.MustCompile(`^process$`, ""), jsre.MustCompile(`queue`, "i")},
	{jsre.MustCompile(`^consume$`, ""), jsre.MustCompile(`channel`, "i")},
}

var backgroundConstructors = jskit.NewSet("Worker", "CronJob")
var moduleResolutionExtensions = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}

// A watch build may reuse an unchanged file's nodes while callers in other files change.
type hotPathState struct {
	pathRanks          map[*ast.SourceFile]model.HotPath
	nodeRanks          map[*ast.Node]model.HotPath
	callSitesByFile    map[*ast.SourceFile]map[string][]*ast.Node
	callerIndexes      map[string]callerFileGroup
	callers            map[*ast.Node]callerSearch
	crossConfigCallers map[*ast.Node]callerSearch
}

var hotPathStateKey = rule.NewKey[*hotPathState](unitID + ".hot-path")

func newHotPathState() *hotPathState {
	return &hotPathState{
		pathRanks:          map[*ast.SourceFile]model.HotPath{},
		nodeRanks:          map[*ast.Node]model.HotPath{},
		callSitesByFile:    map[*ast.SourceFile]map[string][]*ast.Node{},
		callers:            map[*ast.Node]callerSearch{},
		crossConfigCallers: map[*ast.Node]callerSearch{},
	}
}

func hotPathStateOf(context *rule.Context) *hotPathState {
	if context.Program == nil {
		return newHotPathState()
	}
	return hotPathStateKey.InProgram(context.Program, newHotPathState)
}

func result(rank, reason string) model.HotPath {
	return model.HotPath{Rank: rank, Reason: reason}
}

func (state *hotPathState) pathRank(context *rule.Context, source *ast.SourceFile) model.HotPath {
	if rank, ok := state.pathRanks[source]; ok {
		return rank
	}
	file := source.FileName()
	var rank model.HotPath
	switch {
	case IsTestSource(context.FS(), file):
		rank = result("test", "test source")
	case IsSeedSource(context.FS(), file) || scriptPathPattern.Test(file):
		rank = result("script", "script, seed or migration source")
	case backgroundPathPattern.Test(file):
		rank = result("background", "job, worker or queue source")
	}
	state.pathRanks[source] = rank
	return rank
}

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
		expression := tsx.Unreparse(modifier.Expression())
		if expression.Kind == ast.KindCallExpression {
			expression = tsx.Unreparse(expression.Expression())
		}
		if expression.Kind == ast.KindIdentifier {
			names = append(names, expression.Text())
		}
	}
	return names
}

// calleeNames is calleeNames of hot-path-graph.ts, with "" for a missing part.
func calleeNames(call *ast.Node) (method string, receiverName string) {
	callee := ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll)
	if callee.Kind == ast.KindIdentifier {
		return callee.Text(), ""
	}
	if callee.Kind != ast.KindPropertyAccessExpression {
		return "", ""
	}
	receiver := ast.SkipOuterExpressions(tsx.Unreparse(callee.Expression()), ast.OEKAll)
	switch receiver.Kind {
	case ast.KindIdentifier:
		receiverName = receiver.Text()
	case ast.KindPropertyAccessExpression:
		receiverName = receiver.Name().Text()
	}
	return callee.Name().Text(), receiverName
}

func registersBackgroundWork(call *ast.Node) bool {
	if call.Kind == ast.KindNewExpression {
		callee := tsx.Unreparse(call.Expression())
		return ast.IsIdentifier(callee) && backgroundConstructors.Has(callee.Text())
	}
	if call.Kind != ast.KindCallExpression {
		return false
	}
	method, receiver := calleeNames(call)
	for _, registration := range backgroundRegistrations {
		if registration.method.Test(method) && registration.receiver.Test(receiver) {
			return true
		}
	}
	return false
}

func isBackgroundEntry(node *ast.Node) bool {
	if node.Kind == ast.KindMethodDeclaration || node.Kind == ast.KindClassDeclaration {
		for _, name := range decoratorNames(node) {
			if backgroundDecorators.Has(name) {
				return true
			}
		}
		return false
	}
	if node.Kind != ast.KindFunctionExpression && node.Kind != ast.KindArrowFunction {
		return false
	}
	parent := tsx.Parent(node)
	return (ast.IsCallExpression(parent) || ast.IsNewExpression(parent)) && registersBackgroundWork(parent)
}

// declarationOf is declarationOf of hot-path-graph.ts: the named declaration that holds a function, or nil.
func declarationOf(functionNode *ast.Node) *ast.Node {
	if functionNode.Kind == ast.KindFunctionDeclaration || functionNode.Kind == ast.KindMethodDeclaration {
		if functionNode.Name() != nil {
			return functionNode
		}
		return nil
	}
	variable := tsx.Parent(functionNode)
	if variable != nil && variable.Kind == ast.KindVariableDeclaration && variable.Name().Kind == ast.KindIdentifier {
		return variable
	}
	return nil
}

// What the code around node directly is, innermost ancestor first.
func directRank(node *ast.Node) model.HotPath {
	var background model.HotPath
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if requestsources.IsRequestHandler(current) {
			return result("request", "inside a request handler")
		}
		if background.Rank == "" && isBackgroundEntry(current) {
			background = result("background", "scheduled or queue job")
		}
	}
	return background
}

func nearestNamedFunction(node *ast.Node) *ast.Node {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if ast.IsFunctionLike(current) && declarationOf(current) != nil {
			return current
		}
	}
	return nil
}

type callerFileGroup struct {
	sources       []*ast.SourceFile
	testsExcluded bool
}

func indexCallerFiles(context *rule.Context) map[string]callerFileGroup {
	if context.Program == nil || context.Program.TS == nil {
		return nil
	}
	filesByName := map[string]callerFileGroup{}
	for _, source := range context.Program.TS.SourceFiles() {
		if !isProjectSourceCandidate(source) {
			continue
		}
		for _, name := range projectCallerNames(context, source).Values() {
			group := filesByName[name]
			group.sources = append(group.sources, source)
			filesByName[name] = group
		}
	}
	return filesByName
}

// Test classification probes workspace paths. Only probe matching files, before counting them against the cap.
func (state *hotPathState) callerFiles(context *rule.Context, name string) []*ast.SourceFile {
	if state.callerIndexes == nil {
		state.callerIndexes = indexCallerFiles(context)
	}
	group, found := state.callerIndexes[name]
	if !found || group.testsExcluded {
		return group.sources
	}
	group.sources = slices.DeleteFunc(group.sources, func(source *ast.SourceFile) bool {
		return IsTestSource(context.FS(), source.FileName())
	})
	group.testsExcluded = true
	state.callerIndexes[name] = group
	return group.sources
}

// calleeNameNode is calleeNameNode of hot-path-graph.ts: the identifier or member name a call names, or nil.
func calleeNameNode(call *ast.Node) *ast.Node {
	callee := ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll)
	if callee.Kind == ast.KindIdentifier {
		return callee
	}
	if callee.Kind == ast.KindPropertyAccessExpression {
		return callee.Name()
	}
	return nil
}

// callSites is callSites of hot-path-graph.ts: every call in the file keyed by callee name, so a file is walked once
// however many names ask about it.
func (state *hotPathState) callSites(file *ast.SourceFile) map[string][]*ast.Node {
	if state.callSitesByFile[file] != nil {
		return state.callSitesByFile[file]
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
	state.callSitesByFile[file] = byName
	return byName
}

func sameDeclaration(candidate *ast.Node, target *ast.Node) bool {
	if candidate == target {
		return true
	}
	return system.FileKey(ast.GetSourceFileOfNode(candidate).FileName()) == system.FileKey(ast.GetSourceFileOfNode(target).FileName()) &&
		candidate.Pos() == target.Pos() && candidate.End() == target.End()
}

// resolveRequirePath is resolveRequirePath of hot-path-graph.ts: the file a relative require names, or "".
func resolveRequirePath(context *rule.Context, fromFile string, specifier string) string {
	if !strings.HasPrefix(specifier, ".") {
		return ""
	}
	base := tspath.ResolvePath(tspath.GetDirectoryPath(fromFile), specifier)
	candidates := []string{base}
	for _, extension := range moduleResolutionExtensions {
		candidates = append(candidates, base+extension)
	}
	for _, extension := range moduleResolutionExtensions {
		candidates = append(candidates, tspath.CombinePaths(base, "index"+extension))
	}
	for _, candidate := range candidates {
		if isExistingFile(context, candidate) {
			return candidate
		}
	}
	return ""
}

// A candidate can vanish mid-scan or sit below a file. Neither is a match.
func isExistingFile(context *rule.Context, candidate string) bool {
	return context.FS().FileExists(candidate)
}

// matchesCommonJsRequire is matchesCommonJsRequire of hot-path-graph.ts: `const { f } = require('./x')` binds the
// declaration.
func matchesCommonJsRequire(context *rule.Context, nameNode *ast.Node, declaration *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(nameNode)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	binding := symbol.Declarations[0]
	if binding.Kind != ast.KindBindingElement || tsx.Parent(binding).Kind != ast.KindObjectBindingPattern {
		return false
	}
	variable := tsx.Parent(tsx.Parent(binding))
	if variable.Kind != ast.KindVariableDeclaration || variable.Initializer() == nil {
		return false
	}
	initializer := ast.SkipOuterExpressions(tsx.Unreparse(variable.Initializer()), ast.OEKAll)
	if initializer.Kind != ast.KindCallExpression {
		return false
	}
	callee := tsx.Unreparse(initializer.Expression())
	if !ast.IsIdentifier(callee) || callee.Text() != "require" {
		return false
	}
	arguments := tsx.Arguments(initializer)
	if len(arguments) != 1 || !ast.IsStringLiteralLike(tsx.Unreparse(arguments[0])) {
		return false
	}
	valueType := typeChecker.GetTypeAtLocation(nameNode)
	if typeSymbol := valueType.Symbol(); typeSymbol != nil {
		for _, candidate := range typeSymbol.Declarations {
			if sameDeclaration(candidate, declaration) {
				return true
			}
		}
	}
	for _, signature := range typeChecker.GetCallSignatures(valueType) {
		if signatureDeclaration := signature.Declaration(); signatureDeclaration != nil &&
			sameDeclaration(signatureDeclaration, declaration) {
			return true
		}
	}
	// However the file exports the name (`export function`, `export { f }`, `module.exports`), a same-named binding
	// required from the declaring file is that function.
	if binding.AsBindingElement().PropertyName != nil {
		return false
	}
	resolved := resolveRequirePath(context, ast.GetSourceFileOfNode(nameNode).FileName(), tsx.Unreparse(arguments[0]).Text())
	return resolved != "" && system.FileKey(resolved) == system.FileKey(ast.GetSourceFileOfNode(declaration).FileName())
}

func callsDeclaration(context *rule.Context, call *ast.Node, declaration *ast.Node, typeChecker *checker.Checker) bool {
	nameNode := calleeNameNode(call)
	if nameNode == nil {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(nameNode)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol != nil {
		for _, candidate := range symbol.Declarations {
			if sameDeclaration(candidate, declaration) {
				return true
			}
		}
	}
	return matchesCommonJsRequire(context, nameNode, declaration, typeChecker)
}

func callsOtherFunction(call *ast.Node, typeChecker *checker.Checker) bool {
	name := calleeNameNode(call)
	if name == nil {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil {
		return false
	}
	for _, candidate := range symbol.Declarations {
		if ast.IsFunctionLike(candidate) {
			return true
		}
		if ast.IsVariableDeclaration(candidate) && candidate.Initializer() != nil && ast.IsFunctionLike(ast.SkipOuterExpressions(tsx.Unreparse(candidate.Initializer()), ast.OEKAll)) {
			return true
		}
	}
	return false
}

// callerSearch is CallerSearch of hot-path-graph.ts.
type callerSearch struct {
	calls []*ast.Node
	// complete is false when the name was too common, call sites were capped, or a same-named call did not resolve.
	complete bool
}

// Hot-path ranking runs for every finding. Only caller counting opts into sibling programs.
func (state *hotPathState) findCallers(context *rule.Context, functionNode *ast.Node, crossConfig bool) callerSearch {
	cache := state.callers
	if crossConfig {
		cache = state.crossConfigCallers
	}
	if cached, ok := cache[functionNode]; ok {
		return cached
	}
	search := state.searchCallers(context, functionNode, crossConfig)
	cache[functionNode] = search
	return search
}

type callSiteResult struct {
	capped, unresolved bool
	calls              []*ast.Node
}

func (state *hotPathState) collectCallSitesFromFiles(sources []*ast.SourceFile, name string, candidates *[]*ast.Node, typeChecker *checker.Checker) callSiteResult {
	var local callSiteResult
files:
	for _, source := range sources {
		for _, site := range state.callSites(source)[name] {
			if len(*candidates)+len(local.calls) >= maxCallSites {
				local.capped = true
				break files
			}
			local.calls = append(local.calls, site)
		}
	}
	*candidates = append(*candidates, local.calls...)
	for _, call := range local.calls {
		if !resolvesCallee(call, typeChecker) {
			local.unresolved = true
			break
		}
	}
	return local
}

type siblingMatch struct {
	entry     SiblingConfigEntry
	fileNames []string
}

func siblingMatchesForName(context *rule.Context, declaration *ast.Node, name string) []siblingMatch {
	var byEntry []siblingMatch
	for _, entry := range siblingConfigs(context, declaration) {
		var matched []string
		for _, file := range entry.Files {
			if file.Names.Has(name) {
				matched = append(matched, file.FileName)
			}
		}
		if len(matched) > 0 {
			byEntry = append(byEntry, siblingMatch{entry, matched})
		}
	}
	return byEntry
}

func (state *hotPathState) collectSiblingCallers(context *rule.Context, declaration *ast.Node, name string, byEntry []siblingMatch, candidates *[]*ast.Node) callSiteResult {
	var found callSiteResult
	for _, match := range byEntry {
		program := siblingProgramFor(context, match.entry)
		typeChecker, release := program.GetTypeChecker(stdcontext.Background())
		defer release()
		var sources []*ast.SourceFile
		for _, fileName := range match.fileNames {
			if source := program.GetSourceFile(fileName); source != nil {
				sources = append(sources, source)
			}
		}
		sibling := state.collectCallSitesFromFiles(sources, name, candidates, typeChecker)
		found.unresolved = found.unresolved || sibling.unresolved
		for _, call := range sibling.calls {
			if callsDeclaration(context, call, declaration, typeChecker) {
				found.calls = append(found.calls, call)
			} else if !callsOtherFunction(call, typeChecker) {
				// A same-named binding without its own function may still be this declaration.
				found.unresolved = true
			}
		}
		if sibling.capped {
			found.capped = true
			break
		}
	}
	return found
}

// declarationName is `'text' in nameNode ? nameNode.text : undefined` of searchCallers.
func declarationName(declaration *ast.Node) (string, bool) {
	name := declaration.Name()
	switch name.Kind {
	case ast.KindIdentifier, ast.KindPrivateIdentifier, ast.KindStringLiteral, ast.KindNumericLiteral,
		ast.KindBigIntLiteral, ast.KindNoSubstitutionTemplateLiteral:
		return name.Text(), true
	}
	return "", false
}

func (state *hotPathState) searchCallers(context *rule.Context, functionNode *ast.Node, crossConfig bool) callerSearch {
	declaration := declarationOf(functionNode)
	if declaration == nil {
		return callerSearch{}
	}
	name, hasName := declarationName(declaration)
	if !hasName {
		return callerSearch{}
	}
	files := state.callerFiles(context, name)
	var byEntry []siblingMatch
	if crossConfig {
		byEntry = siblingMatchesForName(context, declaration, name)
	}
	totalFiles := len(files)
	for _, match := range byEntry {
		totalFiles += len(match.fileNames)
	}
	if totalFiles == 0 {
		return callerSearch{complete: true}
	}
	if totalFiles > maxCallerFiles {
		return callerSearch{}
	}
	var candidates, calls []*ast.Node
	main := state.collectCallSitesFromFiles(files, name, &candidates, context.Checker)
	for _, call := range main.calls {
		if callsDeclaration(context, call, declaration, context.Checker) {
			calls = append(calls, call)
		}
	}
	if main.capped || len(byEntry) == 0 {
		return callerSearch{calls: calls, complete: !main.capped && !main.unresolved}
	}
	sibling := state.collectSiblingCallers(context, declaration, name, byEntry, &candidates)
	return callerSearch{calls: append(calls, sibling.calls...), complete: !sibling.capped && !main.unresolved && !sibling.unresolved}
}

func resolvesCallee(call *ast.Node, typeChecker *checker.Checker) bool {
	nameNode := calleeNameNode(call)
	if nameNode == nil {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(nameNode)
	return symbol != nil && len(symbol.Declarations) > 0
}

func CallersOf(context *rule.Context, functionNode *ast.Node) []*ast.Node {
	return hotPathStateOf(context).findCallers(context, functionNode, false).calls
}

// A string-literal method name such as 'a[' can hold any regular-expression metacharacter.
func renamedPattern(name string) *jsre.Regexp {
	escaped := system.EscapeRegExp(name)
	return jsre.MustCompile("(?<![\\w$])"+escaped+"\\s+as(?![\\w$])|export\\s+default\\s+"+escaped+"(?![\\w$])|"+
		"\\{[^}]*(?<![\\w$])['\"`]?"+escaped+"['\"`]?\\s*\\]?\\s*:\\s*[A-Za-z_$][\\w$]*[^}]*\\}\\s*=\\s*require\\s*\\(|"+
		// A computed key read from a variable can name any export.
		"\\{[^}]*\\[[^\\]'\"`]*\\]\\s*:[^}]*\\}\\s*=\\s*require\\s*\\(|"+
		// A direct alias, typed or after other declarators: the whole initializer is the bare name, not a
		// call or a member access. A trailing comment may follow, and a next line that starts with `(`, `.`
		// or an operator (`/` outside a comment, `in`, `instanceof`) continues the expression instead.
		"(?:const|let|var)\\s+(?:[A-Za-z_$][\\w$]*\\s*=[^;,\\n]*,\\s*)*(?!"+escaped+"\\s*[:=])[A-Za-z_$][\\w$]*"+
		"(?:\\s*:(?:[^=;]|=>)*)?\\s*=\\s*"+escaped+"[ \\t]*(?:\\/\\/[^\\n]*|\\/\\*[\\s\\S]*?\\*\\/[ \\t]*)?"+
		"(?:[;,]|\\r?\\n(?![ \\t\\r\\n]*(?:[(.[`?+\\-*%&|^<>=]|\\/(?![/*])|(?:instanceof|in)(?![\\w$])))|$)|"+
		"exports\\.[A-Za-z_$][\\w$]*\\s*=\\s*"+escaped+"(?![\\w$])|"+
		"module\\.exports\\s*=\\s*\\{[^}]*:\\s*"+escaped+"(?![\\w$])", "")
}

// Calls are indexed by declared name, so a default export, a renamed import or re-export,
// a CommonJS rename or a direct alias can hide calls made through the new name.
func mayBeRenamed(context *rule.Context, declaration *ast.Node) bool {
	if ast.IsFunctionDeclaration(declaration) && ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsDefault != 0 {
		return true
	}
	name, hasName := declarationName(declaration)
	if !hasName {
		return true
	}
	renamed := renamedPattern(name)
	aliasesMember := coresyntaxast.MemberAliasMatcher(name)
	mayRename := func(text string) bool {
		return strings.Contains(text, name) && (renamed.Test(text) || aliasesMember(text))
	}
	for _, source := range ProjectSources(context) {
		if mayRename(source.Text()) {
			return true
		}
	}
	for _, entry := range siblingConfigs(context, declaration) {
		for _, file := range entry.Files {
			if mayRename(file.Text) {
				return true
			}
		}
	}
	return false
}

// AllProjectCallers returns every call outside tests or ok=false for a common name, too many
// call sites, an unresolved call or a rename. Callback references are not calls.
func AllProjectCallers(context *rule.Context, functionNode *ast.Node) (calls []*ast.Node, ok bool) {
	search := hotPathStateOf(context).findCallers(context, functionNode, true)
	declaration := declarationOf(functionNode)
	if !search.complete || declaration == nil || mayBeRenamed(context, declaration) {
		return nil, false
	}
	return search.calls, true
}

// InspectCaller can read calls from either program directly. Both use the same Go syntax kinds.
func InspectCaller[Result any](call *ast.Node, inspect func(call *ast.Node) Result) Result {
	return inspect(call)
}

// reachableRank is reachableRank of hot-path-graph.ts: request when a project function is called, within a few hops,
// from a request handler; otherwise background when a job calls it.
func (state *hotPathState) reachableRank(context *rule.Context, functionNode *ast.Node) model.HotPath {
	type pendingFunction struct {
		declaration *ast.Node
		hops        int
	}
	// Visit callers in distance order so a longer route cannot consume a shared caller's hop budget.
	pending := []pendingFunction{{functionNode, 1}}
	visited := map[*ast.Node]bool{functionNode: true}
	var best model.HotPath
	for index := 0; index < len(pending); index++ {
		declaration, hops := pending[index].declaration, pending[index].hops
		for _, call := range state.findCallers(context, declaration, false).calls {
			direct := directRank(call)
			hasDirect := direct.Rank != ""
			if direct.Rank == "request" {
				if hops == 1 {
					return result("request", "called from a request handler")
				}
				return result("request", "reachable from a request handler in "+jskit.NumberToString(float64(hops))+" calls")
			}
			if hasDirect && best.Rank == "" {
				best = result("background", "called from a background job")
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
	return best
}

func (state *hotPathState) classify(context *rule.Context, node *ast.Node) model.HotPath {
	byPath := state.pathRank(context, ast.GetSourceFileOfNode(node))
	if byPath.Rank != "" && byPath.Rank != "background" {
		return byPath
	}
	if direct := directRank(node); direct.Rank != "" {
		return direct
	}
	if byPath.Rank != "" {
		return byPath
	}
	owner := nearestNamedFunction(node)
	if owner == nil {
		return result("unknown", "no request or job entry found")
	}
	if known, ok := state.nodeRanks[owner]; ok {
		return known
	}
	ranked := state.reachableRank(context, owner)
	if ranked.Rank == "" {
		ranked = result("unknown", "no request or job entry found")
	}
	state.nodeRanks[owner] = ranked
	return ranked
}

// HotPathOf never throws. An unresolvable program or node means "unknown".
func HotPathOf(context *rule.Context, node *ast.Node) model.HotPath {
	return func() (rank model.HotPath) {
		defer func() {
			if recover() != nil {
				rank = result("unknown", "call graph unavailable")
			}
		}()
		return hotPathStateOf(context).classify(context, node)
	}()
}
