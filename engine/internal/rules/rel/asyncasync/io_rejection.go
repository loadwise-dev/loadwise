package asyncasync

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// How many project functions a proof follows from the call to the operation that fails.
const maxRejectionDepth = 4

// Packages whose asynchronous calls report a network, database, queue or disk failure by rejecting.
var ioModules = jskit.SetOf(
	"@prisma/client", "@redis/client", "axios", "bull", "bullmq", "cache-manager", "fs-extra", "fs/promises",
	"ioredis", "mongodb", "mongoose", "mysql2", "mysql2/promise", "node:fs/promises", "node-telegram-bot-api",
	"nodemailer", "pg", "redis", "typeorm",
)

// ioTypeOf reports a type name, or a class of the project that extends one, imported from such a package.
func ioTypeOf(name *ast.Node, context *rule.Context, depth int) bool {
	if name == nil || depth > maxRejectionDepth {
		return false
	}
	if ast.IsQualifiedName(name) {
		name = name.AsQualifiedName().Left
	}
	if binding := securitybindings.ImportedFrom(name, context.Checker); binding != nil && ioModules[binding.Module] {
		return true
	}
	symbol := context.Checker.GetSymbolAtLocation(name)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = context.Checker.GetAliasedSymbol(symbol)
	}
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if ast.IsClassDeclaration(declaration) && extendsIOType(declaration, context, depth) {
			return true
		}
	}
	return false
}

func extendsIOType(declaration *ast.Node, context *rule.Context, depth int) bool {
	clauses := declaration.ClassLikeData().HeritageClauses
	if clauses == nil {
		return false
	}
	for _, clause := range clauses.Nodes {
		for _, parent := range clause.AsHeritageClause().Types.Nodes {
			if ioTypeOf(parent.Expression(), context, depth+1) {
				return true
			}
		}
	}
	return false
}

// holdsIOClient reports a value that is such a client: the package itself, `new Client()`, or a variable, property
// or parameter annotated with its type.
func holdsIOClient(receiver *ast.Node, context *rule.Context, depth int) bool {
	receiver = skipOuterExpressions(receiver)
	if depth > maxRejectionDepth {
		return false
	}
	if ast.IsNewExpression(receiver) {
		return ioTypeOf(receiver.Expression(), context, depth)
	}
	name := receiver
	if ast.IsPropertyAccessExpression(receiver) {
		if receiver.Name().Text() == "promises" && ast.IsIdentifier(receiver.Expression()) {
			binding := securitybindings.ImportedFrom(receiver.Expression(), context.Checker)
			return binding != nil && (binding.Module == "fs" || binding.Module == "node:fs")
		}
		name = receiver.Name()
	} else if !ast.IsIdentifier(receiver) {
		return false
	}
	if binding := securitybindings.ImportedFrom(receiver, context.Checker); binding != nil && ioModules[binding.Module] {
		return true
	}
	symbol := context.Checker.GetSymbolAtLocation(name)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = context.Checker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || len(symbol.Declarations) != 1 {
		return false
	}
	declaration := symbol.Declarations[0]
	switch declaration.Kind {
	case ast.KindParameter, ast.KindPropertyDeclaration, ast.KindVariableDeclaration, ast.KindPropertySignature:
	default:
		return false
	}
	if annotation := tsx.DeclaredType(declaration); annotation != nil && ast.IsTypeReferenceNode(annotation) {
		return ioTypeOf(annotation.AsTypeReferenceNode().TypeName, context, depth)
	}
	if declaration.Kind == ast.KindPropertySignature || declaration.Initializer() == nil {
		return false
	}
	return holdsIOClient(declaration.Initializer(), context, depth+1)
}

// absorbsRejection reports a promise chain with a link that handles every failure below it:
// `query().catch(() => []).then(format)`. A handler that can itself reject absorbs nothing.
func absorbsRejection(chain *ast.Node, context *rule.Context) bool {
	for ast.IsCallExpression(chain) {
		callee := skipOuterExpressions(expressionOf(chain))
		method, _ := coresyntaxast.StaticMemberName(callee)
		if !chainMethods[method] {
			return false
		}
		handlerIndex := map[string]int{"catch": 0, "then": 1}
		if index, takesHandler := handlerIndex[method]; takesHandler && hasRejectionHandler(chain, index, context) &&
			handlesRejection(argumentAt(chain, index), context, nil) {
			return true
		}
		chain = skipOuterExpressions(expressionOf(callee))
	}
	return false
}

// ioCall reports a call made on such a client, however long the member chain: `this.prisma.user.update()`.
func ioCall(call *ast.Node, context *rule.Context) bool {
	if absorbsRejection(call, context) {
		return false
	}
	callee := skipOuterExpressions(expressionOf(call))
	if ast.IsIdentifier(callee) {
		binding := securitybindings.ImportedFrom(callee, context.Checker)
		return binding != nil && ioModules[binding.Module]
	}
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	// react-query names the variant that rejects `mutateAsync`; `mutate` handles failures itself.
	if callee.Name().Text() == "mutateAsync" {
		return true
	}
	// Registering a listener returns the client, not a promise.
	if emitterMethods[callee.Name().Text()] {
		return false
	}
	for receiver := skipOuterExpressions(expressionOf(callee)); ; receiver = skipOuterExpressions(expressionOf(receiver)) {
		if holdsIOClient(receiver, context, 0) {
			return true
		}
		if !ast.IsPropertyAccessExpression(receiver) && !ast.IsCallExpression(receiver) {
			return false
		}
	}
}

// A race can already have a winner. Only consider a fresh operation competing
// with a timer that cannot resolve synchronously.
func timedRaceMayReject(call *ast.Node, context *rule.Context) bool {
	if len(tsx.Arguments(call)) != 1 {
		return false
	}
	list := skipOuterExpressions(argumentAt(call, 0))
	if !ast.IsArrayLiteralExpression(list) || len(list.Elements()) != 2 {
		return false
	}
	work, timer := skipOuterExpressions(list.Elements()[0]), skipOuterExpressions(list.Elements()[1])
	if ast.IsNewExpression(work) {
		work, timer = timer, work
	}
	if !ast.IsCallExpression(work) || !raceResolutionTimer(timer, context) {
		return false
	}
	checker := context.Checker
	method := skipOuterExpressions(expressionOf(call))
	promise := skipOuterExpressions(expressionOf(method))
	writes := assignedBindings(ast.GetSourceFileOfNode(call), context)
	if declaredOutsideDefaultLibrary(call, context) || writes[checker.GetSymbolAtLocation(method.Name())] ||
		writes[checker.GetSymbolAtLocation(promise)] || writes[checker.GetTypeAtLocation(promise).Symbol()] {
		return false
	}
	// A client method or wrapper may return an already fulfilled promise.
	// Only trust operations with a known native rejection path.
	callee := skipOuterExpressions(expressionOf(work))
	if coresyntaxast.IsUnshadowedGlobal(callee, "fetch", checker) {
		return !writes[checker.GetSymbolAtLocation(callee)]
	}
	return isExplicitRejection(work, context) &&
		!writes[checker.GetPropertyOfType(checker.GetTypeAtLocation(promise), "reject")]
}

func raceResolutionTimer(timer *ast.Node, context *rule.Context) bool {
	if !ast.IsNewExpression(timer) || len(tsx.Arguments(timer)) != 1 ||
		!coresyntaxast.IsUnshadowedGlobal(skipOuterExpressions(expressionOf(timer)), "Promise", context.Checker) {
		return false
	}
	executor := skipOuterExpressions(argumentAt(timer, 0))
	if !isArrowOrFunctionExpression(executor) || hasAsteriskToken(executor) || len(tsx.Parameters(executor)) != 1 {
		return false
	}
	resolve := tsx.Parameters(executor)[0]
	body := singleBranchStatement(executor.Body())
	if ast.IsExpressionStatement(body) {
		body = expressionOf(body)
	}
	if !ast.IsCallExpression(body) || len(tsx.Arguments(body)) != 2 || !ast.IsNumericLiteral(argumentAt(body, 1)) {
		return false
	}
	schedule := skipOuterExpressions(expressionOf(body))
	callback := skipOuterExpressions(argumentAt(body, 0))
	if !ast.IsIdentifier(callback) || !ast.IsIdentifier(resolve.Name()) ||
		!coresyntaxast.IsUnshadowedGlobal(schedule, "setTimeout", context.Checker) ||
		assignedBindings(ast.GetSourceFileOfNode(timer), context)[context.Checker.GetSymbolAtLocation(schedule)] {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(callback)
	return symbol != nil && symbol.ValueDeclaration == resolve
}

// rejectionSearch is one proof's walk through project functions. A shared helper is reached through many callers, so
// the calls already read without finding a failure are kept.
type rejectionSearch struct {
	// Only the initial function is known to run. A nested mapper, for
	// example, can be skipped entirely when its input is empty.
	root   *ast.Node
	active []*ast.Node
	// The active functions that recursion ran back into. Such a call is not followed, so the answer holds only while
	// those functions are active.
	recursed rejectionDependencies
	// For each call without a failure, the functions its answers depended on.
	harmless map[rejectionVisit][]rejectionDependencies
}

// Only back edges need storage, and there can be at most maxRejectionDepth
// distinct ancestors. Merge by identity, even when a helper changes depth.
type rejectionDependencies []*ast.Node

func (dependencies *rejectionDependencies) add(functions ...*ast.Node) {
	for _, function := range functions {
		if !slices.Contains(*dependencies, function) {
			*dependencies = append(*dependencies, function)
		}
	}
}

// rejectionVisit is a call and the depth it was read at, which decides how far below it the proof may look.
type rejectionVisit struct {
	invocation *ast.Node
	depth      int
}

func newRejectionSearch() *rejectionSearch {
	return &rejectionSearch{active: make([]*ast.Node, 0, maxRejectionDepth)}
}

func (search *rejectionSearch) knownHarmless(visit rejectionVisit) bool {
	for _, recursed := range search.harmless[visit] {
		if search.allActive(recursed) {
			search.recursed.add(recursed...)
			return true
		}
	}
	return false
}

func (search *rejectionSearch) allActive(functions rejectionDependencies) bool {
	for _, function := range functions {
		if !slices.Contains(search.active, function) {
			return false
		}
	}
	return true
}

// Knex builders are lazy. Only use this proof when the result is adopted,
// never for a discarded builder or a method that merely compiles the query.
func knexFirstQuery(first *ast.Node, context *rule.Context) bool {
	receiver := skipOuterExpressions(expressionOf(first))
	for _, step := range []string{"from", "select"} {
		if !ast.IsCallExpression(receiver) || ast.IsOptionalChain(receiver) {
			return false
		}
		method := skipOuterExpressions(expressionOf(receiver))
		if !ast.IsPropertyAccessExpression(method) || method.Name().Text() != step {
			return false
		}
		receiver = skipOuterExpressions(expressionOf(method))
	}
	binding := securitybindings.DeclaredTypeImport(receiver, context.Checker)
	return binding != nil && binding.Module == "knex" && binding.Exported != nil && *binding.Exported == "Knex"
}

// Sequelize's instance save can reject on validation or database failure. Other
// methods on the same subclass may be entirely local, including an override of save.
func inheritedSequelizeSave(callee, invocation *ast.Node, context *rule.Context) bool {
	receiver := expressionOf(callee)
	if invocation == nil || !ast.IsIdentifier(receiver) {
		return false
	}
	checker := context.Checker
	binding := checker.GetSymbolAtLocation(receiver)
	if binding == nil || binding.ValueDeclaration == nil || binding.ValueDeclaration.Kind != ast.KindParameter {
		return false
	}
	model := checker.GetTypeAtLocation(receiver).Symbol()
	if model == nil || len(model.Declarations) != 1 || !ast.IsClassDeclaration(model.Declarations[0]) {
		return false
	}
	clauses := model.Declarations[0].AsClassDeclaration().HeritageClauses
	if clauses == nil || len(clauses.Nodes) == 0 {
		return false
	}
	base := clauses.Nodes[0].AsHeritageClause()
	if base.Token != ast.KindExtendsKeyword || len(base.Types.Nodes) != 1 {
		return false
	}
	parent := securitybindings.ImportedFrom(base.Types.Nodes[0].Expression(), checker)
	if parent == nil || parent.Module != "sequelize" || parent.Exported == nil || *parent.Exported != "Model" {
		return false
	}
	// A structurally compatible argument or subclass can provide its own save.
	index := slices.Index(tsx.Parameters(coresyntaxast.EnclosingFunction(receiver)), binding.ValueDeclaration)
	arguments := astkit.Arguments(invocation)
	if index < 0 || index >= len(arguments) || slices.ContainsFunc(arguments, ast.IsSpreadElement) ||
		checker.GetTypeAtLocation(skipOuterExpressions(arguments[index])).Symbol() != model {
		return false
	}
	method := checker.GetSymbolAtLocation(callee.Name())
	if method != nil {
		for _, declaration := range method.Declarations {
			if !ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
				return false
			}
		}
	}
	writes := assignedBindings(ast.GetSourceFileOfNode(callee), context)
	return !writes[binding] && !writes[model] && !writes[method]
}

// operationMayReject reports an awaited or discarded value that can fail: an input or output call, or a project
// function that waits for one and lets the failure through.
func operationMayReject(value, invocation *ast.Node, context *rule.Context, search *rejectionSearch) bool {
	value = skipOuterExpressions(value)
	if !ast.IsCallExpression(value) {
		return false
	}
	if rejectingOperation(value, context) {
		return true
	}
	callee := skipOuterExpressions(expressionOf(value))
	if ast.IsPropertyAccessExpression(callee) {
		switch callee.Name().Text() {
		case "catch":
			return false
		case "then", "finally":
			return argumentAt(value, 1) == nil && operationMayReject(expressionOf(callee), invocation, context, search)
		case "json":
			if !ast.IsOptionalChain(value) && nativeBodyJSON(value, callee, context) {
				return true
			}
		case "first":
			if !ast.IsOptionalChain(value) && knexFirstQuery(callee, context) {
				return true
			}
		case "findMany":
			if invocation != nil && !ast.IsOptionalChain(value) && ast.IsAwaitExpression(value.Parent) &&
				generatedPrismaRead(callee, context) {
				return true
			}
		case "save":
			if len(search.active) == 1 && !ast.IsOptionalChain(value) && inheritedSequelizeSave(callee, invocation, context) {
				return true
			}
		case "all":
			if coresyntaxast.IsUnshadowedGlobal(skipOuterExpressions(expressionOf(callee)), "Promise", context.Checker) {
				return anyElementMayReject(argumentAt(value, 0), invocation, context, search)
			}
		}
	}
	if ioCall(value, context) {
		return true
	}
	helper := calleeImplementation(value, context)
	return helper != nil && implementationMayReject(value, helper, context, search)
}

// anyElementMayReject reads `[a(), b()]` and `items.map(async (item) => ...)` given to Promise.all.
func anyElementMayReject(list, invocation *ast.Node, context *rule.Context, search *rejectionSearch) bool {
	if list == nil {
		return false
	}
	list = skipOuterExpressions(list)
	if ast.IsArrayLiteralExpression(list) {
		return slices.ContainsFunc(list.Elements(), func(element *ast.Node) bool {
			return operationMayReject(element, invocation, context, search)
		})
	}
	if !ast.IsCallExpression(list) {
		return false
	}
	member := skipOuterExpressions(expressionOf(list))
	if name, _ := coresyntaxast.StaticMemberName(member); name != "map" {
		return false
	}
	callback := asyncCallbackAt(list, 0)
	if callback == nil {
		return false
	}
	// A custom map can borrow Array's signature but defer or handle the work.
	receiver := context.Checker.GetTypeAtLocation(expressionOf(member))
	types := []*checker.Type{receiver}
	if receiver.IsUnion() {
		types = receiver.Types()
	}
	for _, candidate := range types {
		if !context.Checker.IsArrayType(candidate) && !candidate.IsTupleType() {
			return false
		}
	}
	return collections.IsStandardArrayCall(list, context.Checker) && uncaughtRejection(nil, callback, context, search)
}

// invocation is the call of the function being read, so branches its arguments decide are left out. It is nil for a
// callback, whose arguments are unknown.
func implementationMayReject(invocation, helper *ast.Node, context *rule.Context, search *rejectionSearch) bool {
	visit := rejectionVisit{invocation, len(search.active)}
	if visit.depth >= maxRejectionDepth || hasAsteriskToken(helper) {
		return false
	}
	if slices.Contains(search.active, helper) {
		search.recursed.add(helper)
		return false
	}
	// A completed visit already checked this invocation's binding.
	if search.harmless != nil && search.knownHarmless(visit) {
		return false
	}
	if ast.IsBlock(helper.Body()) && !ast.IsMethodDeclaration(helper) && !stableFunction(helper, context) {
		return false
	}
	// A fresh search ends with this call. Callback searches already have
	// a root and can reuse sibling visits even at depth zero.
	freshRoot := search.root == nil
	outer := search.recursed
	search.recursed = nil
	search.active = append(search.active, helper)
	rejects := uncaughtRejection(invocation, helper, context, search)
	search.active = search.active[:visit.depth]
	if index := slices.Index(search.recursed, helper); index >= 0 {
		search.recursed = slices.Delete(search.recursed, index, index+1)
	}
	if !rejects && !freshRoot {
		if search.harmless == nil {
			search.harmless = make(map[rejectionVisit][]rejectionDependencies)
		}
		search.harmless[visit] = append(search.harmless[visit], search.recursed)
	}
	outer.add(search.recursed...)
	search.recursed = outer
	return rejects
}

// uncaughtRejection finds an await, or in an async function a returned promise, whose failure no local catch sees.
func uncaughtRejection(invocation, function *ast.Node, context *rule.Context, search *rejectionSearch) bool {
	if search.root == nil {
		search.root = function
	}
	body := function.Body()
	if body == nil {
		return false
	}
	if !ast.IsBlock(body) {
		return operationMayReject(body, invocation, context, search) || awaitsRejection(invocation, function, body, context, search)
	}
	return awaitsRejection(invocation, function, body, context, search)
}

// The logger may itself throw. Either way this handler cannot turn a failure
// into a successful return. Keep calls with arbitrary argument effects out.
func logsAndRethrows(clause *ast.Node) bool {
	handler := clause.AsCatchClause()
	binding := handler.VariableDeclaration
	steps := tsx.Statements(handler.Block)
	if binding == nil || !ast.IsIdentifier(binding.Name()) || len(steps) != 2 ||
		!ast.IsExpressionStatement(steps[0]) || !ast.IsThrowStatement(steps[1]) {
		return false
	}
	thrown := steps[1].Expression()
	call := steps[0].Expression()
	if thrown == nil || !ast.IsIdentifier(thrown) || thrown.Text() != binding.Name().Text() ||
		!ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) ||
		!isDiagnosticLogMethod(call.Expression().Name().Text()) || len(tsx.Arguments(call)) != 1 {
		return false
	}
	receiver := call.Expression().Expression()
	if ast.IsPropertyAccessExpression(receiver) {
		receiver = receiver.Expression()
	}
	argument := tsx.Arguments(call)[0]
	if ast.IsPropertyAccessExpression(argument) && argument.Name().Text() == "message" {
		argument = argument.Expression()
	}
	return (ast.IsIdentifier(receiver) || receiver.Kind == ast.KindThisKeyword) &&
		ast.IsIdentifier(argument) && argument.Text() == thrown.Text()
}

// A rethrow proves propagation only. Require a direct global operation at
// the first await, without inferring rejection from names or callbacks.
func startsWithRejectingAwait(block *ast.Node, context *rule.Context) bool {
	steps := tsx.Statements(block)
	if len(steps) == 0 {
		return false
	}
	first := steps[0]
	if ast.IsVariableStatement(first) {
		declarations := first.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
		if len(declarations) == 0 {
			return false
		}
		first = declarations[0].Initializer()
	} else if ast.IsExpressionStatement(first) || ast.IsReturnStatement(first) {
		first = first.Expression()
	}
	if first == nil || !ast.IsAwaitExpression(first) {
		return false
	}
	operation := skipOuterExpressions(first.Expression())
	if !ast.IsCallExpression(operation) || ast.IsOptionalChain(operation) {
		return false
	}
	callee := coresyntaxast.SkipParentheses(operation.Expression())
	name := callee
	if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "reject" {
		name = callee.Name()
	} else if !ast.IsIdentifier(callee) || callee.Text() != "fetch" {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(name)
	return symbol != nil && len(symbol.Declarations) > 0 && !declaredOutsideDefaultLibrary(operation, context) &&
		rejectingOperation(operation, context)
}

// A local declaration or cleanup call before an unconditional return does
// not let the original rejection escape. Analyze cleanup itself separately.
func finallyReturns(block *ast.Node) bool {
	for _, step := range tsx.Statements(block) {
		switch step.Kind {
		case ast.KindReturnStatement:
			return true
		case ast.KindExpressionStatement, ast.KindVariableStatement, ast.KindEmptyStatement:
			continue
		default:
			return false
		}
	}
	return false
}

// Returning a rejected promise bypasses catch, but evaluating its reason can
// still throw synchronously into the catch before Promise.reject runs.
func returnsNativeRejection(block *ast.Node, context *rule.Context) bool {
	steps := tsx.Statements(block)
	if len(steps) != 1 || !ast.IsReturnStatement(steps[0]) || steps[0].Expression() == nil {
		return false
	}
	call := skipOuterExpressions(steps[0].Expression())
	if !isExplicitRejection(call, context) || !nativeRejectIntact(call, context) {
		return false
	}
	args := tsx.Arguments(call)
	if len(args) != 1 || !ast.IsNewExpression(args[0]) {
		return len(args) == 0 || len(args) == 1 && isLiteralPrimitive(args[0], context)
	}
	constructor := args[0].Expression()
	message := tsx.Arguments(args[0])
	symbol := context.Checker.GetSymbolAtLocation(constructor)
	writes := assignedBindings(ast.GetSourceFileOfNode(call), context)
	return coresyntaxast.IsUnshadowedGlobal(constructor, "Error", context.Checker) &&
		symbol != nil && !writes[symbol] && !declaredOutsideDefaultLibrary(args[0], context) &&
		(len(message) == 0 || len(message) == 1 && ast.IsStringLiteralLike(message[0]))
}

func nativeRejectIntact(call *ast.Node, context *rule.Context) bool {
	member := call.Expression()
	if ast.IsOptionalChain(call) || !ast.IsPropertyAccessExpression(member) {
		return false
	}
	method := context.Checker.GetSymbolAtLocation(member.Name())
	if method == nil || len(method.Declarations) == 0 || declaredOutsideDefaultLibrary(call, context) ||
		!coresyntaxast.IsUnshadowedGlobal(member.Expression(), "Promise", context.Checker) {
		return false
	}
	writes := assignedBindings(ast.GetSourceFileOfNode(call), context)
	// A computed write or Object.assign with an opaque source marks the whole constructor.
	return !writes[method] && !writes[context.Checker.GetSymbolAtLocation(member.Expression())] &&
		!writes[context.Checker.GetTypeAtLocation(member.Expression()).Symbol()]
}

func awaitsRejection(invocation, function, node *ast.Node, context *rule.Context, search *rejectionSearch) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	fixed := func(condition *ast.Node) bool {
		return invocation != nil && fixedByCall(condition, invocation, function, context)
	}
	reads := func(child *ast.Node) bool {
		return awaitsRejection(invocation, function, child, context, search)
	}
	switch node.Kind {
	case ast.KindTryStatement:
		guarded := node.AsTryStatement()
		// A return in finally replaces both the try and catch completions.
		// Its own expression can still reject the helper's promise.
		if guarded.FinallyBlock != nil && finallyReturns(guarded.FinallyBlock) {
			return reads(guarded.FinallyBlock)
		}
		if guarded.CatchClause != nil {
			// Earlier guards can return through an alias of a call argument.
			if guarded.FinallyBlock == nil && function == search.root &&
				tsx.Parent(node) == function.Body() && tsx.Statements(function.Body())[0] == node {
				if invocation != nil && coresyntaxast.IsAsyncFunction(function) && returnsNativeRejection(guarded.TryBlock, context) {
					return true
				}
				if (onlyRethrowsCaughtError(guarded.CatchClause) || logsAndRethrows(guarded.CatchClause)) &&
					startsWithRejectingAwait(guarded.TryBlock, context) {
					return true
				}
			}
			return reads(guarded.CatchClause.AsCatchClause().Block) ||
				(guarded.FinallyBlock != nil && reads(guarded.FinallyBlock))
		}
	case ast.KindBlock:
		for _, statement := range tsx.Statements(node) {
			if reads(statement) {
				return true
			}
			if alwaysLeaves(statement) || invocation != nil && returnsForCall(statement, invocation, function, context) {
				return false
			}
		}
		return false
	case ast.KindIfStatement, ast.KindSwitchStatement:
		if fixed(expressionOf(node)) {
			return reads(expressionOf(node))
		}
	case ast.KindConditionalExpression:
		if condition := node.AsConditionalExpression().Condition; fixed(condition) {
			return reads(condition)
		}
	case ast.KindBinaryExpression:
		binary := node.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		if (operator == ast.KindAmpersandAmpersandToken || operator == ast.KindBarBarToken) && fixed(binary.Left) {
			return reads(binary.Left)
		}
	case ast.KindAwaitExpression:
		if operationMayReject(node.Expression(), invocation, context, search) {
			return true
		}
	case ast.KindReturnStatement:
		if node.Expression() == nil {
			return false
		}
		value := skipOuterExpressions(node.Expression())
		block := tsx.Parent(node)
		if owner := tsx.Parent(block); owner != nil && ast.IsTryStatement(owner) && owner.AsTryStatement().FinallyBlock == block {
			// A returned local adopts its initializer's rejection even when the
			// finally return replaces a pending failure from the try block.
			if ast.IsIdentifier(value) {
				symbol := context.Checker.GetSymbolAtLocation(value)
				if symbol == nil || len(symbol.Declarations) != 1 {
					return false
				}
				binding := symbol.Declarations[0]
				if !ast.IsVariableDeclaration(binding) || binding.Initializer() == nil || binding.End() > node.Pos() ||
					binding.Parent.LoadFlags()&ast.NodeFlagsBlockScoped != ast.NodeFlagsConst ||
					tsx.FindAncestor(binding, ast.IsBlock) != block {
					return false
				}
				value = skipOuterExpressions(binding.Initializer())
			}
			if isExplicitRejection(value, context) && !nativeRejectIntact(value, context) {
				break
			}
		}
		if operationMayReject(value, invocation, context, search) {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, reads)
}

// suppliedCallback reports a call of a function the enclosing code was given: a parameter, or a member of one.
func suppliedCallback(call *ast.Node, context *rule.Context) bool {
	callee := skipOuterExpressions(expressionOf(call))
	if !ast.IsIdentifier(callee) || len(astkit.Arguments(call)) >= 3 {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(callee)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return false
	}
	declaration := symbol.Declarations[0]
	if ast.IsBindingElement(declaration) && ast.IsArrayBindingPattern(declaration.Parent) {
		return suppliedEntryHandler(declaration, call, context) && isThenable(context.Checker, context.Checker.GetTypeAtLocation(call))
	}
	for ast.IsBindingElement(declaration) || ast.IsObjectBindingPattern(declaration) {
		declaration = tsx.Parent(declaration)
	}
	return ast.IsParameterDeclaration(declaration)
}

// The value of each Object.entries pair is caller-supplied only when the
// registration code takes the map directly from an otherwise unused parameter.
func suppliedEntryHandler(element, call *ast.Node, context *rule.Context) bool {
	pair := element.Parent
	if len(pair.Elements()) != 2 || pair.Elements()[1] != element || element.Initializer() != nil ||
		element.AsBindingElement().DotDotDotToken != nil || !ast.IsVariableDeclaration(pair.Parent) ||
		!coresyntaxast.IsConstDeclaration(pair.Parent) {
		return false
	}
	loop := pair.Parent.Parent.Parent
	if !ast.IsForOfStatement(loop) {
		return false
	}
	// A conditional or early exit can leave the handler unreachable. Only
	// confirm callbacks whose entire body directly awaits the entry value.
	callback := tsx.FindAncestor(call, ast.IsFunctionLike)
	if callback == nil || callback.Body() == nil {
		return false
	}
	body := singleBranchStatement(callback.Body())
	if ast.IsExpressionStatement(body) || ast.IsReturnStatement(body) {
		body = expressionOf(body)
	}
	await := skipOuterExpressions(body)
	return ast.IsAwaitExpression(await) && skipOuterExpressions(expressionOf(await)) == call &&
		iteratesParameterEntries(loop, context)
}

func iteratesParameterEntries(loop *ast.Node, context *rule.Context) bool {
	entries := skipOuterExpressions(expressionOf(loop))
	if !ast.IsCallExpression(entries) || !ast.IsPropertyAccessExpression(entries.Expression()) ||
		entries.Expression().Name().Text() != "entries" || len(astkit.Arguments(entries)) != 1 ||
		!coresyntaxast.IsUnshadowedGlobal(entries.Expression().Expression(), "Object", context.Checker) {
		return false
	}
	input := astkit.Arguments(entries)[0]
	if !ast.IsIdentifier(input) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(input)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsParameterDeclaration(symbol.ValueDeclaration) {
		return false
	}
	parameter := symbol.ValueDeclaration
	return parameter.Initializer() == nil && parameter.Parent == tsx.FindAncestor(loop, ast.IsFunctionLike) &&
		len(coresyntaxast.ReferencesOf(parameter.Name(), parameter.Parent, context.Checker)) == 1
}
