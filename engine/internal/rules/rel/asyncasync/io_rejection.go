package asyncasync

import (
	"maps"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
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

// rejectionSearch is one proof's walk through project functions. A shared helper is reached through many callers, so
// the calls already read without finding a failure are kept.
type rejectionSearch struct {
	active map[*ast.Node]bool
	// The active functions that recursion ran back into. Such a call is not followed, so the answer holds only while
	// those functions are active.
	recursed map[*ast.Node]bool
	// For each call without a failure, the functions its answers depended on.
	harmless map[rejectionVisit][]map[*ast.Node]bool
}

// rejectionVisit is a call and the depth it was read at, which decides how far below it the proof may look.
type rejectionVisit struct {
	invocation *ast.Node
	depth      int
}

func newRejectionSearch() *rejectionSearch {
	return &rejectionSearch{
		active: map[*ast.Node]bool{}, recursed: map[*ast.Node]bool{}, harmless: map[rejectionVisit][]map[*ast.Node]bool{},
	}
}

func (search *rejectionSearch) knownHarmless(visit rejectionVisit) bool {
	for _, recursed := range search.harmless[visit] {
		if search.allActive(recursed) {
			maps.Copy(search.recursed, recursed)
			return true
		}
	}
	return false
}

func (search *rejectionSearch) allActive(functions map[*ast.Node]bool) bool {
	for function := range functions {
		if !search.active[function] {
			return false
		}
	}
	return true
}

// operationMayReject reports an awaited or discarded value that can fail: an input or output call, or a project
// function that waits for one and lets the failure through.
func operationMayReject(value *ast.Node, context *rule.Context, search *rejectionSearch) bool {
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
			return argumentAt(value, 1) == nil && operationMayReject(expressionOf(callee), context, search)
		case "all":
			if coresyntaxast.IsUnshadowedGlobal(skipOuterExpressions(expressionOf(callee)), "Promise", context.Checker) {
				return anyElementMayReject(argumentAt(value, 0), context, search)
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
func anyElementMayReject(list *ast.Node, context *rule.Context, search *rejectionSearch) bool {
	if list == nil {
		return false
	}
	list = skipOuterExpressions(list)
	if ast.IsArrayLiteralExpression(list) {
		return slices.ContainsFunc(list.Elements(), func(element *ast.Node) bool {
			return operationMayReject(element, context, search)
		})
	}
	if !ast.IsCallExpression(list) {
		return false
	}
	if name, _ := coresyntaxast.StaticMemberName(skipOuterExpressions(expressionOf(list))); name != "map" {
		return false
	}
	callback := asyncCallbackAt(list, 0)
	return callback != nil && uncaughtRejection(nil, callback, context, search)
}

// invocation is the call of the function being read, so branches its arguments decide are left out. It is nil for a
// callback, whose arguments are unknown.
func implementationMayReject(invocation, helper *ast.Node, context *rule.Context, search *rejectionSearch) bool {
	visit := rejectionVisit{invocation, len(search.active)}
	if visit.depth >= maxRejectionDepth || hasAsteriskToken(helper) {
		return false
	}
	if search.active[helper] {
		search.recursed[helper] = true
		return false
	}
	if ast.IsBlock(helper.Body()) && !ast.IsMethodDeclaration(helper) && !stableFunction(helper, context) {
		return false
	}
	if search.knownHarmless(visit) {
		return false
	}
	outer := search.recursed
	search.recursed = map[*ast.Node]bool{}
	search.active[helper] = true
	rejects := uncaughtRejection(invocation, helper, context, search)
	delete(search.active, helper)
	delete(search.recursed, helper)
	if !rejects {
		search.harmless[visit] = append(search.harmless[visit], search.recursed)
	}
	maps.Copy(outer, search.recursed)
	search.recursed = outer
	return rejects
}

// uncaughtRejection finds an await, or in an async function a returned promise, whose failure no local catch sees.
func uncaughtRejection(invocation, function *ast.Node, context *rule.Context, search *rejectionSearch) bool {
	body := function.Body()
	if body == nil {
		return false
	}
	if !ast.IsBlock(body) {
		return operationMayReject(body, context, search) || awaitsRejection(invocation, function, body, context, search)
	}
	return awaitsRejection(invocation, function, body, context, search)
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
		if guarded.CatchClause != nil {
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
		if operationMayReject(node.Expression(), context, search) {
			return true
		}
	case ast.KindReturnStatement:
		if node.Expression() != nil && operationMayReject(node.Expression(), context, search) {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, reads)
}

// suppliedCallback reports a call of a function the enclosing code was given: a parameter, or a member of one.
func suppliedCallback(call *ast.Node, context *rule.Context) bool {
	callee := skipOuterExpressions(expressionOf(call))
	if !ast.IsIdentifier(callee) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(callee)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return false
	}
	declaration := symbol.Declarations[0]
	for ast.IsBindingElement(declaration) || ast.IsObjectBindingPattern(declaration) {
		declaration = tsx.Parent(declaration)
	}
	return ast.IsParameterDeclaration(declaration) && len(astkit.Arguments(call)) < 3
}
