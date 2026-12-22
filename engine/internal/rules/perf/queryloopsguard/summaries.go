// Port of lib/security/taint/summaries.ts.
package queryloopsguard

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Calls followed in both directions, up to the caller hop limit (design section 2.5), over project-local code only:
// return summaries of local helpers, and the call sites that pass arguments into a function's parameters.

// ValidatedArgument is a validation a project helper applies to one parameter, with the argument it was applied to.
type ValidatedArgument struct {
	model.ArgumentValidation
	Argument *ast.Node
}

// pendingSummary is a summary in progress.
type pendingSummary struct {
	fn       *ast.Node
	sinkKind model.SinkKind
	// dependsOn is the lowest position of an in-progress summary whose placeholder this one read; math.MaxInt is the
	// TypeScript `Infinity`.
	dependsOn           int
	truncated           bool
	readsOwnPlaceholder bool
	placeholder         []int
	// Renewed whenever a lookup made while this summary is the innermost one could answer differently.
	epoch int
}

// finalSummary is a summary that never reached the depth limit. `deepestUncut` is the deepest nesting it was computed
// at without a cut; at that depth and every shallower one the result is the same.
type finalSummary struct {
	indexes      []int
	deepestUncut int
}

// TaintSummaryEngine is the summaries object plus a counter that moves whenever a summary was computed from an
// unfinished one, so callers can tell a result that is not yet final, and the current summary nesting depth, on which a
// result computed inside a summary depends. `SummaryEpoch` identifies the state a result that is not final was computed
// under: the summaries in progress with their placeholders, and the stored summaries. While it is unchanged, computing
// that result again gives the same answer.
type TaintSummaryEngine interface {
	model.TaintSummaries
	IncompleteEvents() int
	SummaryDepth() int
	SummaryEpoch() int
	HasNamedCalls(fn *ast.Node) bool
	// UncappedCallSites returns nil when undefined.
	UncappedCallSites(fn *ast.Node) []*ast.Node
}

// Longer helpers are rarely pure transformations; summarising them costs time and invites invented flows.
const maxSummaryStatements = 40

// Re-exports and aliases followed from `new Dao(db)` back to the constructor function's declaration.
const maxConstructorLinks = 6

// Same-named calls resolved with the type checker for one function name. Only names shared by thousands of calls
// (`get`, `handle`, `save` in a large monorepo) reach it.
const maxCallSiteCandidates = 2000

var nodeModulesPath = jsre.MustCompile(`[/\\]node_modules[/\\]`, "")

// IsProjectSource is isProjectSource.
func IsProjectSource(sourceFile *ast.SourceFile) bool {
	return !sourceFile.IsDeclarationFile && !nodeModulesPath.Test(sourceFile.FileName())
}

// The project-local function a call resolves to, or nil (external, unresolved, or an overload set).
func localCallee(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	declaration := resolvedDeclaration(call, typeChecker)
	if declaration == nil {
		declaration = constructorMethod(call, typeChecker)
	}
	if declaration == nil || !ast.IsFunctionLike(declaration) || declaration.Body() == nil {
		return nil
	}
	if IsProjectSource(ast.GetSourceFileOfNode(declaration)) {
		return declaration
	}
	return nil
}

// checker.getResolvedSignature(call)?.declaration.
func resolvedDeclaration(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	signature := typeChecker.GetResolvedSignature(call)
	if signature == nil {
		return nil
	}
	return signature.Declaration()
}

// TypeScript 7 no longer types JavaScript constructor functions, so `dao.find(id)` after `const dao = new Dao(db)`
// resolves to no signature there. The syntax still shows the method: `this.find = (id) => ...` in `Dao`'s body.
func constructorMethod(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	callee := strip(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	receiver := strip(callee.Expression())
	if !ast.IsIdentifier(receiver) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(receiver)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	variable := symbol.Declarations[0]
	if !ast.IsVariableDeclaration(variable) {
		return nil
	}
	created := strip(variable.Initializer())
	if created == nil || !ast.IsNewExpression(created) {
		return nil
	}
	constructor := functionOf(created.Expression(), typeChecker, maxConstructorLinks)
	if constructor == nil {
		return nil
	}
	return thisMethod(constructor, callee.Name().Text())
}

// The function an expression names, through `const Dao = function`, `module.exports.Dao = Dao`,
// `module.exports = { Dao }` and the require or import bindings that read them.
func functionOf(expression *ast.Node, typeChecker *checker.Checker, links int) *ast.Node {
	node := strip(expression)
	if node == nil || links <= 0 {
		return nil
	}
	if ast.IsFunctionExpression(node) {
		return node
	}
	var name *ast.Node
	if ast.IsPropertyAccessExpression(node) {
		name = node.Name()
	} else if ast.IsIdentifier(node) {
		name = node
	}
	var symbol *ast.Symbol
	if name != nil {
		symbol = typeChecker.GetSymbolAtLocation(name)
	}
	if symbol != nil && coresyntaxast.HasBitFlag(symbol.Flags, ast.SymbolFlagsAlias) {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
		if declaration == nil && len(symbol.Declarations) > 0 {
			declaration = symbol.Declarations[0]
		}
	}
	if declaration == nil {
		return nil
	}
	if ast.IsFunctionDeclaration(declaration) {
		return declaration
	}
	if ast.IsVariableDeclaration(declaration) || ast.IsPropertyAssignment(declaration) {
		return functionOf(declaration.Initializer(), typeChecker, links-1)
	}
	if ast.IsShorthandPropertyAssignment(declaration) {
		var value *ast.Node
		if shorthand := typeChecker.GetShorthandAssignmentValueSymbol(declaration); shorthand != nil && len(shorthand.Declarations) > 0 {
			value = shorthand.Declarations[0]
		}
		if value != nil && ast.IsFunctionDeclaration(value) {
			return value
		}
		if value != nil && ast.IsVariableDeclaration(value) {
			return functionOf(value.Initializer(), typeChecker, links-1)
		}
		return nil
	}
	if ast.IsBinaryExpression(declaration) {
		return functionOf(declaration.AsBinaryExpression().Right, typeChecker, links-1)
	}
	return nil
}

// `this.name = function` or an arrow in the constructor's own body; a nested function has its own `this`.
func thisMethod(constructor *ast.Node, name string) *ast.Node {
	body := tsx.Unreparse(constructor.Body())
	if body == nil {
		return nil
	}
	var method *ast.Node
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if method != nil || (node != body && ast.IsFunctionLike(node) && !ast.IsArrowFunction(node)) {
			return
		}
		if ast.IsBinaryExpression(node) {
			binary := node.AsBinaryExpression()
			left := tsx.Unreparse(binary.Left)
			if binary.OperatorToken.Kind == ast.KindEqualsToken && ast.IsPropertyAccessExpression(left) &&
				tsx.Unreparse(left.Expression()).Kind == ast.KindThisKeyword && left.Name().Text() == name {
				value := strip(binary.Right)
				if ast.IsFunctionExpression(value) || ast.IsArrowFunction(value) {
					method = value
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	return method
}

// ReturnedExpressions is returnedExpressions; nil when the TypeScript returns undefined (no body, or too many statements).
func ReturnedExpressions(fn *ast.Node) []*ast.Node {
	if !ast.IsFunctionLikeDeclaration(fn) {
		return nil
	}
	body := tsx.Unreparse(fn.Body())
	if body == nil {
		return nil
	}
	if !ast.IsBlock(body) {
		return []*ast.Node{body}
	}
	if len(tsx.Statements(body)) > maxSummaryStatements {
		return nil
	}
	returned := []*ast.Node{}
	forEachOwnNode(fn, func(node *ast.Node) {
		if ast.IsReturnStatement(node) && node.Expression() != nil {
			returned = append(returned, tsx.Unreparse(node.Expression()))
		}
	})
	return returned
}

// taintSummaryEngine is what createSummaries returns, with its closure state as fields.
type taintSummaryEngine struct {
	program *compiler.Program
	checker *checker.Checker
	// The summaries in progress, outermost first.
	pending            []*pendingSummary
	summaries          map[*ast.Node]map[model.SinkKind]*finalSummary
	truncatedSummaries map[*ast.Node]map[string][]int
	callSitesByDecl    map[*ast.Node][]*ast.Node
	resolvedByName     map[string]map[*ast.Node][]*ast.Node
	cappedNames        map[string]bool
	callsByName        map[string][]*ast.Node
	indexed            bool
	// `import { consume as run }`: a call spelled `run` can still resolve to `consume`.
	aliasSpellings   map[string][]string
	incompleteCount  int
	nextEpochCounter int
	idleEpochValue   int
}

// CreateSummaries is createSummaries.
func CreateSummaries(program *compiler.Program) TaintSummaryEngine {
	return &taintSummaryEngine{
		program:            program,
		checker:            rule.ProgramOf(program).Checker,
		summaries:          make(map[*ast.Node]map[model.SinkKind]*finalSummary),
		truncatedSummaries: make(map[*ast.Node]map[string][]int),
		callSitesByDecl:    make(map[*ast.Node][]*ast.Node),
		resolvedByName:     make(map[string]map[*ast.Node][]*ast.Node),
		cappedNames:        make(map[string]bool),
		aliasSpellings:     make(map[string][]string),
		nextEpochCounter:   1,
	}
}

func (engine *taintSummaryEngine) IncompleteEvents() int { return engine.incompleteCount }
func (engine *taintSummaryEngine) SummaryDepth() int     { return len(engine.pending) }
func (engine *taintSummaryEngine) SummaryEpoch() int {
	if len(engine.pending) == 0 {
		return engine.idleEpochValue
	}
	return engine.pending[len(engine.pending)-1].epoch
}

func (engine *taintSummaryEngine) LocalCallee(call *ast.Node) *ast.Node {
	return localCallee(call, engine.checker)
}

// Parameter indexes whose value can flow to a return of `fn` for a sink kind. `flows(expression, parameterIndex)`
// resolves an expression inside `fn` with only that parameter treated as tainted.
func (engine *taintSummaryEngine) ReturnSummary(fn *ast.Node, sinkKind model.SinkKind, flows func(expression *ast.Node, parameterIndex int) bool) []int {
	pendingPosition := slices.IndexFunc(engine.pending, func(frame *pendingSummary) bool {
		return frame.fn == fn && frame.sinkKind == sinkKind
	})
	if pendingPosition >= 0 {
		// Recursion re-enters here; the provisional summary ends it, and every summary computed since then depends on
		// that placeholder.
		engine.noteIncomplete(pendingPosition)
		engine.pending[pendingPosition].readsOwnPlaceholder = true
		return engine.pending[pendingPosition].placeholder
	}
	byKind := engine.summaries[fn]
	if byKind == nil {
		byKind = make(map[model.SinkKind]*finalSummary)
		engine.summaries[fn] = byKind
	}
	known := byKind[sinkKind]
	depth := len(engine.pending)
	// Deeper than it was verified, a summary could reach the depth limit; reusing it there would make the result
	// depend on which sink was traced first.
	if known != nil && depth <= known.deepestUncut {
		return known.indexes
	}
	if cutAtDepth, found := engine.truncatedSummaryAt(fn, sinkKind, depth); found {
		engine.noteTruncated()
		return cutAtDepth
	}
	if depth >= taintpath.CallerHopLimit() {
		taintpath.RecordTaintLimit(engine.program, taintpath.TaintLimitCallDepth, fn)
		engine.noteTruncated()
		return []int{}
	}
	frame := &pendingSummary{
		fn:          fn,
		sinkKind:    sinkKind,
		dependsOn:   math.MaxInt,
		placeholder: []int{},
		epoch:       engine.nextEpoch(),
	}
	engine.pending = append(engine.pending, frame)
	defer func() {
		engine.pending = engine.pending[:len(engine.pending)-1]
		if len(engine.pending) > 0 {
			outer := engine.pending[len(engine.pending)-1]
			outer.dependsOn = min(outer.dependsOn, frame.dependsOn)
		}
	}()
	indexes := engine.settledSummary(frame, flows)
	// A summary that leaned on an outer pending one is only valid inside that computation.
	if frame.dependsOn < depth {
		return indexes
	}
	// A summary cut short by the depth limit holds only for the depth it was computed at.
	if frame.truncated {
		engine.storeTruncatedSummary(fn, sinkKind, depth, indexes)
	} else {
		byKind[sinkKind] = &finalSummary{indexes: indexes, deepestUncut: depth}
	}
	engine.renewEpochs()
	return indexes
}

func (engine *taintSummaryEngine) nextEpoch() int {
	epoch := engine.nextEpochCounter
	engine.nextEpochCounter++
	return epoch
}

func truncatedKey(sinkKind model.SinkKind, depth int) string {
	return string(sinkKind) + ":" + strconv.Itoa(depth)
}

func (engine *taintSummaryEngine) truncatedSummaryAt(fn *ast.Node, sinkKind model.SinkKind, depth int) ([]int, bool) {
	indexes, found := engine.truncatedSummaries[fn][truncatedKey(sinkKind, depth)]
	return indexes, found
}

func (engine *taintSummaryEngine) storeTruncatedSummary(fn *ast.Node, sinkKind model.SinkKind, depth int, indexes []int) {
	byDepth := engine.truncatedSummaries[fn]
	if byDepth == nil {
		byDepth = make(map[string][]int)
		engine.truncatedSummaries[fn] = byDepth
	}
	byDepth[truncatedKey(sinkKind, depth)] = indexes
}

// A recursive helper reads its own empty placeholder first, so its first result can miss flows that only the full
// summary shows (`f(a, b) { return c ? a : f(b, a); }`); it is recomputed from its own result until that stops
// changing, which takes at most one round per parameter.
func (engine *taintSummaryEngine) settledSummary(frame *pendingSummary, flows func(expression *ast.Node, parameterIndex int) bool) []int {
	fn := frame.fn
	returned := engine.summarizedReturns(fn)
	parameterCount := len(tsx.Parameters(fn))
	indexes := []int{}
	for round := 0; round <= parameterCount; round++ {
		frame.readsOwnPlaceholder = false
		computed := []int{}
		for index := range parameterCount {
			if slices.ContainsFunc(returned, func(expression *ast.Node) bool { return flows(expression, index) }) {
				computed = append(computed, index)
			}
		}
		unchanged := len(computed) == len(indexes)
		indexes = computed
		if !frame.readsOwnPlaceholder || unchanged {
			break
		}
		frame.placeholder = indexes
		frame.epoch = engine.nextEpoch()
	}
	return indexes
}

func (engine *taintSummaryEngine) summarizedReturns(fn *ast.Node) []*ast.Node {
	returned := ReturnedExpressions(fn)
	if returned == nil && ast.IsFunctionLikeDeclaration(fn) && fn.Body() != nil {
		taintpath.RecordTaintLimit(engine.program, taintpath.TaintLimitHelperSize, fn)
	}
	return returned
}

// A newly stored summary can change the answer of a lookup at any nesting depth.
func (engine *taintSummaryEngine) renewEpochs() {
	engine.idleEpochValue = engine.nextEpoch()
	for _, frame := range engine.pending {
		frame.epoch = engine.nextEpoch()
	}
}

// A depth limit cut every summary in progress short; each is still final for its own depth.
func (engine *taintSummaryEngine) noteTruncated() {
	engine.incompleteCount++
	for _, frame := range engine.pending {
		frame.truncated = true
	}
}

func (engine *taintSummaryEngine) noteIncomplete(position int) {
	engine.incompleteCount++
	for index := position + 1; index < len(engine.pending); index++ {
		engine.pending[index].dependsOn = min(engine.pending[index].dependsOn, position)
	}
}

func (engine *taintSummaryEngine) nameIndex() map[string][]*ast.Node {
	if engine.indexed {
		return engine.callsByName
	}
	engine.indexed = true
	engine.callsByName = make(map[string][]*ast.Node)
	scan := rule.ProgramOf(engine.program).Scan
	for _, sourceFile := range engine.program.GetSourceFiles() {
		if !IsProjectSource(sourceFile) {
			continue
		}
		names := namesOf(scan, sourceFile)
		for _, alias := range names.aliases {
			engine.aliasSpellings[alias.name] = append(engine.aliasSpellings[alias.name], alias.spelling)
		}
		for _, named := range names.calls {
			engine.callsByName[named.name] = append(engine.callsByName[named.name], named.call)
		}
	}
	return engine.callsByName
}

// fileNames is what the name index takes from one file, in source order.
type fileNames struct {
	calls   []namedCall
	aliases []aliasSpelling
}

type namedCall struct {
	name string
	call *ast.Node
}

// The facts read syntax only, so every program and shard that holds a shared parsed tree reuses one walk of it.
var fileNamesKey = rule.NewKey[*rule.Memo[*ast.SourceFile, *fileNames]]("queryloopsguard.fileNames")

func namesOf(scan *rule.Scan, sourceFile *ast.SourceFile) *fileNames {
	memo := fileNamesKey.InScan(scan, func() *rule.Memo[*ast.SourceFile, *fileNames] {
		return &rule.Memo[*ast.SourceFile, *fileNames]{}
	})
	return memo.Get(sourceFile, func() *fileNames { return collectNames(sourceFile) })
}

func collectNames(sourceFile *ast.SourceFile) *fileNames {
	names := &fileNames{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if alias, found := aliasOf(node); found {
			names.aliases = append(names.aliases, alias)
		}
		if ast.IsCallExpression(node) {
			if calledName, ok := coresyntaxast.CalleeName(node, nil); ok && calledName != "" {
				names.calls = append(names.calls, namedCall{calledName, node})
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(sourceFile.AsNode())
	// The lists live as long as the scan.
	names.calls = slices.Clone(names.calls)
	names.aliases = slices.Clone(names.aliases)
	return names
}

// Re-exports and imports can each rename the same binding. The set also stops alias cycles; spellings come in the
// order the TypeScript set holds them, which grows while it is read.
func (engine *taintSummaryEngine) callSpellings(name string) []string {
	spellings := []string{name}
	for index := 0; index < len(spellings); index++ {
		for _, alias := range engine.aliasSpellings[spellings[index]] {
			if !slices.Contains(spellings, alias) {
				spellings = append(spellings, alias)
			}
		}
	}
	return spellings
}

// Every project call spelled with the name, before the type checker narrows them to one function.
func (engine *taintSummaryEngine) callsNamed(name string) []*ast.Node {
	indexed := engine.nameIndex()
	calls := []*ast.Node{}
	for _, spelling := range engine.callSpellings(name) {
		calls = append(calls, indexed[spelling]...)
	}
	return calls
}

// Whether any call could reach `fn`, decided from syntax alone so that a lookup stopped at the hop limit costs no
// signature resolution.
func (engine *taintSummaryEngine) HasNamedCalls(fn *ast.Node) bool {
	name, found := functionName(fn)
	if !found {
		return false
	}
	indexed := engine.nameIndex()
	return slices.ContainsFunc(engine.callSpellings(name), func(spelling string) bool {
		_, has := indexed[spelling]
		return has
	})
}

// Every project call whose resolved declaration is `fn`, found through a syntax index by callee name.
func (engine *taintSummaryEngine) CallSites(fn *ast.Node) []*ast.Node {
	if cached, found := engine.callSitesByDecl[fn]; found {
		return cached
	}
	name, _ := functionName(fn)
	if name == "" {
		return []*ast.Node{}
	}
	byDeclaration, found := engine.resolvedByName[name]
	if !found {
		byDeclaration = make(map[*ast.Node][]*ast.Node)
		candidates := engine.callsNamed(name)
		if len(candidates) > maxCallSiteCandidates {
			engine.cappedNames[name] = true
		}
		for _, call := range candidates[:min(len(candidates), maxCallSiteCandidates)] {
			target := resolvedDeclaration(call, engine.checker)
			if target == nil {
				target = constructorMethod(call, engine.checker)
			}
			if target == nil {
				continue
			}
			byDeclaration[target] = append(byDeclaration[target], call)
		}
		engine.resolvedByName[name] = byDeclaration
	}
	// Every function sharing a capped name may have lost call sites, not only the first one asked.
	if engine.cappedNames[name] {
		taintpath.RecordTaintLimit(engine.program, taintpath.TaintLimitCallSiteCap, fn)
	}
	calls := byDeclaration[fn]
	if calls == nil {
		calls = []*ast.Node{}
	}
	engine.callSitesByDecl[fn] = calls
	return calls
}

func (engine *taintSummaryEngine) UncappedCallSites(fn *ast.Node) []*ast.Node {
	name, _ := functionName(fn)
	calls := engine.CallSites(fn)
	if name != "" && !engine.cappedNames[name] {
		return calls
	}
	return nil
}

// ArgumentValidations is argumentValidations: what the project function a call resolves to validates in its
// arguments. The summary module reuses this folder's guards, so it is required on first use.
func ArgumentValidations(call *ast.Node, program *compiler.Program) []ValidatedArgument {
	validates := functionSummariesOf(program).validatesOfCall(call)
	validated := []ValidatedArgument{}
	for _, validation := range validates {
		argument := argumentAt(call, validation.ParameterIndex)
		if argument != nil {
			validated = append(validated, ValidatedArgument{
				ArgumentValidation: model.ArgumentValidation{
					ParameterIndex: validation.ParameterIndex, Kind: string(validation.Kind), Mode: string(validation.Mode),
				},
				Argument: argument,
			})
		}
	}
	return validated
}

// The name under which `aliasOf` records the callers' spellings of a module's default export.
const defaultExportName = "default"

func isRelativeSpecifier(specifier *ast.Node) bool {
	return specifier != nil && ast.IsStringLiteralLike(specifier) && strings.HasPrefix(specifier.Text(), ".")
}

type aliasSpelling struct {
	name     string
	spelling string
}

// Another spelling callers use for a function name: `import { find as lookup }`, `const lookup = find`, and a project
// module's default export read as `import loadDoc from './docs'` or `const loadDoc = require('./docs')`. Package imports
// are left out, so their calls cost no resolution.
func aliasOf(node *ast.Node) (aliasSpelling, bool) {
	if ast.IsFunctionDeclaration(node) && node.Name() != nil &&
		coresyntaxast.HasBitFlag(ast.GetCombinedModifierFlags(node), ast.ModifierFlagsDefault) {
		return aliasSpelling{node.Name().Text(), defaultExportName}, true
	}
	if ast.IsExportAssignment(node) && ast.IsIdentifier(tsx.Unreparse(node.Expression())) {
		return aliasSpelling{tsx.Unreparse(node.Expression()).Text(), defaultExportName}, true
	}
	if ast.IsExportSpecifier(node) {
		specifier := node.AsExportSpecifier()
		if specifier.PropertyName != nil && !specifier.IsTypeOnly {
			return aliasSpelling{specifier.PropertyName.Text(), node.Name().Text()}, true
		}
	}
	if ast.IsImportSpecifier(node) {
		if propertyName := node.AsImportSpecifier().PropertyName; propertyName != nil {
			return aliasSpelling{propertyName.Text(), node.Name().Text()}, true
		}
	}
	if ast.IsImportClause(node) && node.Name() != nil && node.Parent != nil && ast.IsImportDeclaration(node.Parent) &&
		isRelativeSpecifier(node.Parent.AsImportDeclaration().ModuleSpecifier) {
		return aliasSpelling{defaultExportName, node.Name().Text()}, true
	}
	if !ast.IsVariableDeclaration(node) || !ast.IsIdentifier(node.Name()) {
		return aliasSpelling{}, false
	}
	initializer := strip(node.Initializer())
	if initializer != nil && ast.IsIdentifier(initializer) {
		return aliasSpelling{initializer.Text(), node.Name().Text()}, true
	}
	if securitybindings.IsRequireCall(initializer) && isRelativeSpecifier(tsx.Arguments(initializer)[0]) {
		return aliasSpelling{defaultExportName, node.Name().Text()}, true
	}
	return aliasSpelling{}, false
}

// functionName is the name a call spells; found is false when the TypeScript returns undefined.
func functionName(fn *ast.Node) (string, bool) {
	if name := fn.Name(); name != nil && ast.IsIdentifier(name) {
		return name.Text(), true
	}
	return variableName(fn)
}

// `const helper = (value) => ...` is called by the variable's name; `this.find = (value) => ...` in an old-style
// constructor and `{ find: (value) => ... }` by the property's name. An anonymous `export default function`,
// `export default (value) => ...` or `module.exports = function` is called by whatever name its importer chose.
func variableName(fn *ast.Node) (string, bool) {
	declaration := tsx.Parent(fn)
	if declaration == nil {
		return "", false
	}
	if ast.IsVariableDeclaration(declaration) || ast.IsPropertyAssignment(declaration) {
		if ast.IsIdentifier(declaration.Name()) {
			return declaration.Name().Text(), true
		}
		return "", false
	}
	if ast.IsExportAssignment(declaration) || coresyntaxast.HasBitFlag(ast.GetCombinedModifierFlags(fn), ast.ModifierFlagsDefault) {
		return defaultExportName, true
	}
	if ast.IsBinaryExpression(declaration) {
		binary := declaration.AsBinaryExpression()
		left := tsx.Unreparse(binary.Left)
		if tsx.Unreparse(binary.Right) == fn && binary.OperatorToken.Kind == ast.KindEqualsToken && ast.IsPropertyAccessExpression(left) {
			if isModuleExports(left) {
				return defaultExportName, true
			}
			return left.Name().Text(), true
		}
	}
	return "", false
}

func isModuleExports(target *ast.Node) bool {
	receiver := strip(target.Expression())
	return target.Name().Text() == "exports" && ast.IsIdentifier(receiver) && receiver.Text() == "module"
}
