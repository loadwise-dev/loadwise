// Package asyncasync ports the async rules of lib/performance/async (unit R-rel-async-async).
package asyncasync

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// helperContainment is the TS HelperContainment union.
type helperContainment string

const (
	containmentContained helperContainment = "contained"
	containmentDeclared  helperContainment = "declared"
	containmentGuarded   helperContainment = "guarded"
	containmentUnproven  helperContainment = "unproven"
)

const routeRule = "async-route-unhandled-rejection"
const callbackRule = "async-callback-unhandled-rejection"
const routeMessage = "This async Express route handler has no try/catch around its awaits and no `next`, so on Express 4 a rejection never reaches the error middleware: the request hangs until it times out and Node logs an unhandled rejection. Catch the error and pass it to `next(error)`, wrap the handler (for example with express-async-handler), or upgrade to Express 5, which forwards rejections."
const callbackMessage = "This async callback is given to an emitter, timer or scheduler that ignores the promise it returns, so a rejection inside it is unhandled and, on Node 15 and later, crashes the process. Wrap the awaits in try/catch and log or handle the error."
const GUARDED_CALLBACK_MESSAGE = "The awaited helper handles rejections from the operation. Check the arguments, recovery code, and remaining callback work for a separate failure before adding a handler."
const unknownExpressReason = "The Express version could not be read from package.json; Express 5 forwards async rejections to the error middleware, so this only matters on Express 4."

var routeMethods = jskit.SetOf("get", "post", "put", "patch", "delete", "all", "use")
var emitterMethods = jskit.SetOf("on", "once", "addListener")
var timerFunctions = jskit.SetOf("setTimeout", "setInterval", "setImmediate")
var cronReceiver = jsre.MustCompile(`^(?:cron|nodeCron)$`, "")
var requestParameter = jsre.MustCompile(`^_?req(?:uest)?$`, "")
var responseParameter = jsre.MustCompile(`^_?res(?:ponse)?$`, "")

const FIRST_EXPRESS_MAJOR_FORWARDING_REJECTIONS = 5
const expressModule = "express"

// Express's Application and Router types are declared in the serve-static-core typings, not in `express/`.
var expressTypePackages = []string{expressModule, "@types/express", "@types/express-serve-static-core"}
var workerThreadsModule = jsre.MustCompile(`['"](?:node:)?worker_threads['"]`, "")

// The caches below are the module-level WeakMaps of the TypeScript, keyed by checker: one checker serves one program.
var helperContainmentCache = rule.NewKey[map[*ast.Node]helperContainment]("asyncasync.helperContainmentByChecker")
var assignmentsCache = rule.NewKey[map[*ast.SourceFile]map[*ast.Symbol]bool]("asyncasync.assignmentsByChecker")
var expressImportsCache = rule.NewKey[map[*ast.SourceFile]bool]("asyncasync.expressImports")

// skipOuterExpressions is ts.skipOuterExpressions(node) with the default kinds.
func skipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// expressionOf is node.expression as TypeScript has it, without typescript-go's synthesized JSDoc casts.
func expressionOf(node *ast.Node) *ast.Node {
	return tsx.Unreparse(node.Expression())
}

// argumentAt is call.arguments[index], nil when undefined.
func argumentAt(call *ast.Node, index int) *ast.Node {
	arguments := astkit.Arguments(call)
	if index < len(arguments) {
		return arguments[index]
	}
	return nil
}

func isArrowOrFunctionExpression(node *ast.Node) bool {
	return node.Kind == ast.KindArrowFunction || node.Kind == ast.KindFunctionExpression
}

func isAsyncFunctionArgument(node *ast.Node) bool {
	return isArrowOrFunctionExpression(node) && coresyntaxast.IsAsyncFunction(node)
}

// A catch handles failures in its try block. Its own handler and finally block can still fail.
func isCaught(awaitNode *ast.Node, owner *ast.Node, context *rule.Context, acceptRouteCatch bool) bool {
	// A catch that rethrows or returns a rejected promise still needs an outer guard.
	return (awaitNode.Kind == ast.KindAwaitExpression && chainHandlesRejection(expressionOf(awaitNode), context)) ||
		insideTry(awaitNode, owner, acceptRouteCatch)
}

// chainHandlesRejection reports a promise chain ending in a rejection callback that contains the failure:
// `.catch(handler)`, `.then(callback, handler)`, or either of them followed by `.finally(callback)`.
func chainHandlesRejection(expression *ast.Node, context *rule.Context) bool {
	call := skipOuterExpressions(expression)
	if call.Kind != ast.KindCallExpression || expressionOf(call).Kind != ast.KindPropertyAccessExpression {
		return false
	}
	contains := func(index int) bool {
		handler := argumentAt(call, index)
		return handler != nil && handlesRejection(handler, context, nil)
	}
	switch expressionOf(call).Name().Text() {
	case "catch":
		return contains(0)
	case "then":
		return contains(1) && contains(0)
	case "finally":
		return contains(0) && chainHandlesRejection(expressionOf(expressionOf(call)), context)
	}
	return false
}

func insideTry(awaitNode *ast.Node, owner *ast.Node, acceptRouteCatch bool) bool {
	child := awaitNode
	for parent := tsx.Parent(awaitNode); parent != nil && parent != owner; child, parent = parent, tsx.Parent(parent) {
		if parent.Kind != ast.KindTryStatement {
			continue
		}
		tryStatement := parent.AsTryStatement()
		if tryStatement.CatchClause != nil &&
			(child == tryStatement.TryBlock || (acceptRouteCatch && child == tryStatement.CatchClause)) {
			return true
		}
	}
	return false
}

func handlesRejection(handler *ast.Node, context *rule.Context, seen map[*ast.Node]bool) bool {
	typeChecker := context.Checker
	value := skipOuterExpressions(handler)
	if value.Kind == ast.KindVoidExpression || isLiteralPrimitive(value, context) {
		return false
	}
	typ := typeChecker.GetTypeAtLocation(value)
	if typ.Flags()&checker.TypeFlagsAny == 0 && len(typeChecker.GetSignaturesOfType(typ, checker.SignatureKindCall)) == 0 {
		return false
	}
	var helper *ast.Node
	if isArrowOrFunctionExpression(value) {
		helper = value
	} else {
		helper = stableLocalHelper(value, context)
	}
	if helper == nil || helper.Body() == nil || hasAsteriskToken(helper) {
		return true
	}
	if seen[helper] {
		return false
	}
	active := make(map[*ast.Node]bool, len(seen)+1)
	for known := range seen {
		active[known] = true
	}
	active[helper] = true
	body := helper.Body()
	var escapes func(node *ast.Node) bool
	escapes = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		if node.Kind == ast.KindThrowStatement {
			return !insideTry(node, helper, false)
		}
		if node.Kind == ast.KindAwaitExpression {
			if !insideTry(node, helper, false) && rejectionPossible(expressionOf(node), context, active) {
				return true
			}
		} else if node.Kind == ast.KindReturnStatement || (node == body && ast.IsExpression(node)) {
			var result *ast.Node
			if node.Kind == ast.KindReturnStatement {
				result = expressionOf(node)
			} else {
				result = node
			}
			if result != nil && rejectionPossible(result, context, active) {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, escapes)
	}
	return !escapes(body)
}

func rejectionPossible(expression *ast.Node, context *rule.Context, seen map[*ast.Node]bool) bool {
	typeChecker := context.Checker
	value := skipOuterExpressions(expression)
	if value.Kind == ast.KindAwaitExpression {
		return false
	}
	if call := catchCall(value); call != nil {
		if handler := argumentAt(call, 0); handler != nil {
			return !handlesRejection(handler, context, seen)
		}
	}
	if value.Kind == ast.KindCallExpression && expressionOf(value).Kind == ast.KindPropertyAccessExpression &&
		expressionOf(value).Name().Text() == "resolve" &&
		coresyntaxast.IsUnshadowedGlobal(expressionOf(expressionOf(value)), "Promise", typeChecker) &&
		(len(astkit.Arguments(value)) == 0 || isLiteralPrimitive(argumentAt(value, 0), context)) {
		return false
	}
	typ := typeChecker.GetTypeAtLocation(value)
	if typeChecker.GetPropertyOfType(typ, "then") != nil {
		return true
	}
	if typ.IsUnion() {
		for _, member := range typ.Types() {
			if typeChecker.GetPropertyOfType(member, "then") != nil {
				return true
			}
		}
	}
	return false
}

func catchCall(expression *ast.Node) *ast.Node {
	call := skipOuterExpressions(expression)
	if call.Kind == ast.KindCallExpression && expressionOf(call).Kind == ast.KindPropertyAccessExpression &&
		expressionOf(call).Name().Text() == "catch" {
		return call
	}
	return nil
}

func primitiveReturn(typ *checker.Type) bool {
	if typ.IsUnion() {
		members := typ.Types()
		if len(members) == 0 {
			return false
		}
		for _, member := range members {
			if !primitiveReturn(member) {
				return false
			}
		}
		return true
	}
	return typ.Flags()&(checker.TypeFlagsStringLike|checker.TypeFlagsNumberLike|checker.TypeFlagsBooleanLike|
		checker.TypeFlagsBigIntLike|checker.TypeFlagsESSymbolLike|checker.TypeFlagsUndefined|checker.TypeFlagsNull|
		checker.TypeFlagsVoid) != 0
}

func isLiteralPrimitive(node *ast.Node, context *rule.Context) bool {
	return coresyntaxast.IsUnshadowedGlobal(node, "undefined", context.Checker) ||
		ast.IsStringLiteralLike(node) ||
		node.Kind == ast.KindNumericLiteral ||
		node.Kind == ast.KindBigIntLiteral ||
		node.Kind == ast.KindTrueKeyword ||
		node.Kind == ast.KindFalseKeyword ||
		node.Kind == ast.KindNullKeyword
}

func isInertArgument(node *ast.Node, context *rule.Context) bool {
	if isLiteralPrimitive(node, context) {
		return true
	}
	if node.Kind != ast.KindIdentifier {
		return false
	}
	symbol := sharedmisc.SymbolOf(node, context.Checker)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	return ast.GetSourceFileOfNode(declaration) == ast.GetSourceFileOfNode(node) &&
		(declaration.Kind == ast.KindParameter ||
			(declaration.Kind == ast.KindVariableDeclaration && declaration.Initializer() != nil && declaration.End() < node.Pos()))
}

func assignedBindings(sourceFile *ast.SourceFile, context *rule.Context) map[*ast.Symbol]bool {
	typeChecker := context.Checker
	byFile := assignmentsCache.InProgram(context.Program, func() map[*ast.SourceFile]map[*ast.Symbol]bool {
		return map[*ast.SourceFile]map[*ast.Symbol]bool{}
	})
	if known, ok := byFile[sourceFile]; ok {
		return known
	}
	assigned := map[*ast.Symbol]bool{}
	markMember := func(receiver *ast.Node, name *string) {
		target := skipOuterExpressions(receiver)
		typ := typeChecker.GetTypeAtLocation(target)
		// A const alias annotated as any can hide the instance type of its initializer.
		for typ.Flags()&checker.TypeFlagsAny != 0 && target.Kind == ast.KindIdentifier {
			initializer := sharedmisc.ConstInitializer(target, typeChecker)
			if initializer == nil || ast.GetSourceFileOfNode(initializer) != ast.GetSourceFileOfNode(target) ||
				initializer.End() > target.Pos() {
				break
			}
			target = initializer
			typ = typeChecker.GetTypeAtLocation(target)
		}
		var symbol *ast.Symbol
		if name == nil {
			symbol = typ.Symbol()
		} else {
			symbol = typeChecker.GetPropertyOfType(typ, *name)
		}
		if symbol != nil {
			assigned[symbol] = true
		}
	}
	markAssignedProperties := func(call *ast.Node) {
		arguments := astkit.Arguments(call)
		receiver := arguments[0]
		for _, source := range arguments[1:] {
			if source.Kind != ast.KindObjectLiteralExpression {
				markMember(receiver, nil)
				continue
			}
			for _, property := range source.Properties() {
				if name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil); ok {
					markMember(receiver, &name)
				} else {
					markMember(receiver, nil)
				}
			}
		}
	}
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		var symbol *ast.Symbol
		if node.Kind == ast.KindIdentifier && ast.IsAssignmentTarget(node) {
			symbol = sharedmisc.SymbolOf(node, typeChecker)
		} else if node.Kind == ast.KindPropertyAccessExpression && ast.IsAssignmentTarget(node) {
			symbol = typeChecker.GetSymbolAtLocation(node.Name())
			if symbol == nil {
				name := node.Name().Text()
				markMember(expressionOf(node), &name)
			}
		} else if node.Kind == ast.KindElementAccessExpression && ast.IsAssignmentTarget(node) {
			key := skipOuterExpressions(tsx.Unreparse(node.AsElementAccessExpression().ArgumentExpression))
			var name *string
			if ast.IsStringLiteralLike(key) {
				text := key.Text()
				name = &text
			} else if keyType := typeChecker.GetTypeAtLocation(key); keyType.Flags()&checker.TypeFlagsStringLiteral != 0 {
				if text, isString := keyType.AsLiteralType().Value().(string); isString {
					name = &text
				}
			}
			// A dynamic key could replace any field on this receiver.
			markMember(expressionOf(node), name)
		} else if node.Kind == ast.KindCallExpression && expressionOf(node).Kind == ast.KindPropertyAccessExpression &&
			len(astkit.Arguments(node)) > 1 {
			method := expressionOf(node).Name().Text()
			receiver := expressionOf(expressionOf(node))
			if method == "assign" && coresyntaxast.IsUnshadowedGlobal(receiver, "Object", typeChecker) {
				markAssignedProperties(node)
			} else if (method == "defineProperty" && coresyntaxast.IsUnshadowedGlobal(receiver, "Object", typeChecker)) ||
				(method == "set" && coresyntaxast.IsUnshadowedGlobal(receiver, "Reflect", typeChecker)) {
				key := skipOuterExpressions(argumentAt(node, 1))
				var name *string
				if ast.IsStringLiteralLike(key) {
					text := key.Text()
					name = &text
				}
				markMember(argumentAt(node, 0), name)
			}
		}
		if symbol != nil {
			assigned[symbol] = true
		}
		return false
	}, nil)
	byFile[sourceFile] = assigned
	return assigned
}

// Only follow a private member when the file never assigns another implementation.
func stableLocalHelper(expression *ast.Node, context *rule.Context) *ast.Node {
	typeChecker := context.Checker
	target := skipOuterExpressions(expression)
	member := target.Kind == ast.KindPropertyAccessExpression && expressionOf(target).Kind == ast.KindThisKeyword
	if !member && target.Kind != ast.KindIdentifier {
		return nil
	}
	var symbol *ast.Symbol
	if member {
		symbol = typeChecker.GetSymbolAtLocation(target.Name())
	} else {
		symbol = typeChecker.GetSymbolAtLocation(target)
	}
	if symbol == nil || len(symbol.Declarations) != 1 {
		return nil
	}
	declaration := symbol.Declarations[0]
	source := ast.GetSourceFileOfNode(expression)
	if ast.GetSourceFileOfNode(declaration) != source {
		return nil
	}
	if !member && declaration.Kind == ast.KindFunctionDeclaration {
		if assignedBindings(source, context)[symbol] {
			return nil
		}
		return declaration
	}
	if member {
		if !(declaration.Kind == ast.KindPropertyDeclaration || declaration.Kind == ast.KindMethodDeclaration) ||
			(ast.CanHaveDecorators(declaration) && len(declaration.Decorators()) > 0) ||
			!(declaration.Name().Kind == ast.KindPrivateIdentifier || tsx.HasModifier(declaration, ast.KindPrivateKeyword)) ||
			assignedBindings(source, context)[symbol] {
			return nil
		}
		owner := typeChecker.GetTypeAtLocation(tsx.Parent(declaration)).Symbol()
		if owner == nil || assignedBindings(source, context)[owner] {
			return nil
		}
		if declaration.Kind == ast.KindMethodDeclaration {
			if !hasAsteriskToken(declaration) && tsx.HasModifier(declaration, ast.KindStaticKeyword) {
				return declaration
			}
			return nil
		}
	} else if declaration.Kind != ast.KindVariableDeclaration || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	if declaration.Initializer() == nil {
		return nil
	}
	initializer := skipOuterExpressions(declaration.Initializer())
	if isArrowOrFunctionExpression(initializer) {
		return initializer
	}
	return nil
}

func startsAsyncWork(node *ast.Node, context *rule.Context) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if node.Kind == ast.KindAwaitExpression ||
		(node.Kind == ast.KindCallExpression && mayAdoptRejection(context.Checker.GetTypeAtLocation(node), context)) {
		return true
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return startsAsyncWork(child, context) })
}

func isDiagnostic(expression *ast.Node, context *rule.Context) bool {
	if expression.Kind != ast.KindCallExpression || expressionOf(expression).Kind != ast.KindPropertyAccessExpression {
		return false
	}
	method := expressionOf(expression)
	for _, argument := range astkit.Arguments(expression) {
		if startsAsyncWork(argument, context) {
			return false
		}
	}
	methodName := method.Name().Text()
	return (coresyntaxast.IsUnshadowedGlobal(expressionOf(method), "console", context.Checker) &&
		(methodName == "error" || methodName == "warn" || methodName == "log")) ||
		(coresyntaxast.IsUnshadowedGlobal(expressionOf(method), "window", context.Checker) && methodName == "alert")
}

// A plain object with static data properties and no "then" cannot adopt a rejected promise.
func isDataObject(value *ast.Node, context *rule.Context) bool {
	if value.Kind != ast.KindObjectLiteralExpression {
		return false
	}
	for _, property := range value.Properties() {
		if !(property.Kind == ast.KindPropertyAssignment || property.Kind == ast.KindShorthandPropertyAssignment) {
			return false
		}
		name := property.Name()
		if !(name.Kind == ast.KindIdentifier || ast.IsStringLiteralLike(name)) ||
			name.Text() == "then" || name.Text() == "__proto__" || startsAsyncWork(property, context) {
			return false
		}
	}
	return true
}

func mayAdoptRejection(typ *checker.Type, context *rule.Context) bool {
	if typ.IsUnion() {
		for _, member := range typ.Types() {
			if mayAdoptRejection(member, context) {
				return true
			}
		}
		return false
	}
	return typ.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown|checker.TypeFlagsTypeParameter|checker.TypeFlagsNonPrimitive) != 0 ||
		context.Checker.GetPropertyOfType(typ, "then") != nil
}

// A declared object type can hide a promise returned by the initializer.
func returnedValueMayAdoptRejection(value *ast.Node, typ *checker.Type, context *rule.Context) bool {
	for value.Kind == ast.KindIdentifier {
		if typ.Flags()&checker.TypeFlagsNonPrimitive == 0 && mayAdoptRejection(typ, context) {
			return true
		}
		initializer := sharedmisc.ConstInitializer(value, context.Checker)
		if initializer == nil || ast.GetSourceFileOfNode(initializer) != ast.GetSourceFileOfNode(value) ||
			initializer.End() > value.Pos() {
			break
		}
		value = initializer
		typ = context.Checker.GetTypeAtLocation(value)
	}
	return mayAdoptRejection(typ, context)
}

// Even non-thenable data can throw while being constructed (e.g. { value: read() }).
func inertReturnExpression(value *ast.Node, context *rule.Context) bool {
	node := skipOuterExpressions(value)
	if node.Kind == ast.KindArrayLiteralExpression {
		for _, element := range node.Elements() {
			if element.Kind != ast.KindOmittedExpression && !inertReturnExpression(element, context) {
				return false
			}
		}
		return true
	}
	if node.Kind == ast.KindObjectLiteralExpression {
		for _, property := range node.Properties() {
			if !(property.Kind == ast.KindPropertyAssignment || property.Kind == ast.KindShorthandPropertyAssignment) {
				return false
			}
			name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil)
			if !ok || name == "__proto__" {
				return false
			}
			var inner *ast.Node
			if property.Kind == ast.KindPropertyAssignment {
				inner = tsx.Unreparse(property.Initializer())
			} else {
				inner = property.Name()
			}
			if !inertReturnExpression(inner, context) {
				return false
			}
		}
		return true
	}
	return isInertArgument(node, context)
}

func isJsonParse(value *ast.Node, context *rule.Context) bool {
	return value.Kind == ast.KindCallExpression &&
		len(astkit.Arguments(value)) == 1 &&
		expressionOf(value).Kind == ast.KindPropertyAccessExpression &&
		expressionOf(value).Name().Text() == "parse" &&
		coresyntaxast.IsUnshadowedGlobal(expressionOf(expressionOf(value)), "JSON", context.Checker)
}

func recoveryBlock(block *ast.Node, context *rule.Context) helperContainment {
	result := containmentContained
	for _, statement := range tsx.Statements(block) {
		if statement.Kind == ast.KindExpressionStatement && isDiagnostic(expressionOf(statement), context) {
			result = containmentGuarded
			continue
		}
		if statement.Kind != ast.KindReturnStatement {
			return containmentUnproven
		}
		if statement.Expression() == nil || isLiteralPrimitive(skipOuterExpressions(statement.Expression()), context) {
			continue
		}
		if !relcore.ReturnsStatus(statement, context.Checker) {
			return containmentUnproven
		}
		result = containmentGuarded
	}
	return result
}

func classifyPromiseCatch(call *ast.Node, context *rule.Context) helperContainment {
	method := expressionOf(call)
	if method.Kind != ast.KindPropertyAccessExpression {
		return containmentUnproven
	}
	promise := context.Checker.GetTypeAtLocation(expressionOf(method)).Symbol()
	if promise == nil || promise.Name != "Promise" {
		return containmentUnproven
	}
	declaredInDefaultLibrary := false
	for _, declaration := range promise.Declarations {
		if reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(declaration)) {
			declaredInDefaultLibrary = true
			break
		}
	}
	if !declaredInDefaultLibrary {
		return containmentUnproven
	}
	var handler *ast.Node
	if first := argumentAt(call, 0); first != nil {
		handler = skipOuterExpressions(first)
	}
	if handler == nil || !isArrowOrFunctionExpression(handler) || coresyntaxast.IsAsyncFunction(handler) {
		return containmentUnproven
	}
	for _, parameter := range tsx.Parameters(handler) {
		if parameter.Name().Kind != ast.KindIdentifier || parameter.Initializer() != nil {
			return containmentUnproven
		}
	}
	var rejectionHandled bool
	if body := handler.Body(); body.Kind == ast.KindBlock {
		rejectionHandled = recoveryBlock(body, context) != containmentUnproven
	} else {
		rejectionHandled = isLiteralPrimitive(body, context) || isDiagnostic(body, context)
	}
	// The rejection is handled; the call producing the promise or its diagnostics could still throw.
	if rejectionHandled {
		return containmentGuarded
	}
	return containmentUnproven
}

func classifyLocalHelper(helper *ast.Node, context *rule.Context) helperContainment {
	typeChecker := context.Checker
	body := helper.Body()
	if body == nil {
		return containmentUnproven
	}
	for _, parameter := range tsx.Parameters(helper) {
		if parameter.Name().Kind != ast.KindIdentifier || parameter.Initializer() != nil {
			return containmentUnproven
		}
	}
	var only *ast.Node
	var returned *ast.Node
	if body.Kind == ast.KindBlock {
		if statements := tsx.Statements(body); len(statements) == 1 {
			only = statements[0]
		}
		if only != nil && only.Kind == ast.KindReturnStatement {
			returned = expressionOf(only)
		}
	} else {
		returned = body
	}
	if returned != nil {
		if call := catchCall(returned); call != nil {
			return classifyPromiseCatch(call, context)
		}
	}
	guarded := only
	if guarded == nil && body.Kind == ast.KindBlock {
		guarded = relcore.GuardedRead(body, typeChecker)
	}
	if !coresyntaxast.IsAsyncFunction(helper) || guarded == nil || guarded.Kind != ast.KindTryStatement {
		return containmentUnproven
	}
	tryStatement := guarded.AsTryStatement()
	if tryStatement.CatchClause == nil || tryStatement.FinallyBlock != nil {
		return containmentUnproven
	}
	catchClause := tryStatement.CatchClause.AsCatchClause()
	if catchClause.VariableDeclaration != nil && catchClause.VariableDeclaration.Name().Kind != ast.KindIdentifier {
		return containmentUnproven
	}
	recovery := recoveryBlock(catchClause.Block, context)
	if recovery == containmentUnproven {
		return recovery
	}
	unproven := false
	declared := false
	var declaredReturn *checker.Type
	if declaredType := tsx.DeclaredType(helper); declaredType != nil {
		declaredReturn = typeChecker.LoadwiseGetAwaitedType(typeChecker.GetTypeAtLocation(declaredType))
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if unproven || ast.IsFunctionLike(node) {
			return
		}
		if node.Kind == ast.KindReturnStatement && node.Expression() != nil {
			returnedValue := skipOuterExpressions(node.Expression())
			if returnedValue.Kind == ast.KindAwaitExpression || isJsonParse(returnedValue, context) ||
				isDataObject(returnedValue, context) {
				return
			}
			typ := typeChecker.GetTypeAtLocation(returnedValue)
			if primitiveReturn(typ) {
				return
			}
			if typ.Flags()&checker.TypeFlagsAny != 0 && returnedValue.Kind == ast.KindIdentifier &&
				declaredReturn != nil && primitiveReturn(declaredReturn) {
				declared = true
			} else {
				unproven = true
			}
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(tryStatement.TryBlock)
	if unproven {
		return containmentUnproven
	}
	if only == nil || helper.Kind == ast.KindMethodDeclaration {
		return containmentGuarded
	}
	if declared {
		return containmentDeclared
	}
	return recovery
}

func localHelperContainment(expression *ast.Node, context *rule.Context) helperContainment {
	call := skipOuterExpressions(expression)
	if call.Kind != ast.KindCallExpression {
		return containmentUnproven
	}
	propertyArgument := false
	for _, argument := range astkit.Arguments(call) {
		root := skipOuterExpressions(argument)
		for root.Kind == ast.KindPropertyAccessExpression {
			root = expressionOf(root)
		}
		if !(root.Kind == ast.KindThisKeyword || isInertArgument(root, context)) {
			return containmentUnproven
		}
		if root != argument {
			propertyArgument = true
		}
	}
	helper := stableLocalHelper(expressionOf(call), context)
	if helper == nil {
		return containmentUnproven
	}
	byHelper := helperContainmentCache.InProgram(context.Program, func() map[*ast.Node]helperContainment {
		return map[*ast.Node]helperContainment{}
	})
	result, known := byHelper[helper]
	if !known {
		result = classifyLocalHelper(helper, context)
		byHelper[helper] = result
	}
	if result == containmentContained && propertyArgument {
		return containmentGuarded
	}
	return result
}

// Awaits of `fn` itself (nested functions handle their own) that a try/catch does not cover.
func callbackAwaitContainment(fn *ast.Node, context *rule.Context, route bool) helperContainment {
	found := containmentContained
	sawHelper := false
	var exits []*ast.Node
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found == containmentUnproven || (node != fn && ast.IsFunctionLike(node)) {
			return
		}
		if !route && (node.Kind == ast.KindThrowStatement || (node.Kind == ast.KindReturnStatement && node.Expression() != nil)) {
			exits = append(exits, node)
		}
		awaits := node.Kind == ast.KindAwaitExpression ||
			(node.Kind == ast.KindForOfStatement && node.AsForInOrOfStatement().AwaitModifier != nil)
		// The route rule deliberately credits an explicit error handler; callback helpers need stricter containment.
		if awaits && !isCaught(node, fn, context, route) {
			containment := containmentUnproven
			if !route && node.Kind == ast.KindAwaitExpression {
				containment = localHelperContainment(expressionOf(node), context)
			}
			sawHelper = true
			if containment == containmentUnproven || containment == containmentDeclared || found == containmentContained {
				found = containment
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(fn.Body())
	// A handled await cannot cover a separate throw or a returned promise that the caller ignores.
	if !route && sawHelper && !exitsStayContained(exits, fn, context) {
		return containmentUnproven
	}
	return found
}

// exitsStayContained reports whether no throw or return of `fn` can reject past the handled awaits.
func exitsStayContained(exits []*ast.Node, fn *ast.Node, context *rule.Context) bool {
	typeChecker := context.Checker
	for _, exit := range exits {
		if exit.Kind == ast.KindThrowStatement {
			if !isCaught(exit, fn, context, false) {
				return false
			}
			continue
		}
		if exit.Kind != ast.KindReturnStatement || exit.Expression() == nil {
			continue
		}
		value := skipOuterExpressions(exit.Expression())
		if value.Kind == ast.KindAwaitExpression {
			continue
		}
		typ := typeChecker.GetTypeAtLocation(value)
		if !primitiveReturn(typ) &&
			(returnedValueMayAdoptRejection(value, typ, context) || !inertReturnExpression(value, context)) {
			return false
		}
	}
	return true
}

// parameterName is the name of an identifier parameter; false where TypeScript has undefined.
func parameterName(parameter *ast.Node) (string, bool) {
	if parameter != nil && parameter.Name().Kind == ast.KindIdentifier {
		return parameter.Name().Text(), true
	}
	return "", false
}

func looksLikeExpressHandler(fn *ast.Node) bool {
	parameters := tsx.Parameters(fn)
	// A third parameter is `next` (or an error handler's), so the handler can forward errors itself.
	if len(parameters) != 2 {
		return false
	}
	request, _ := parameterName(parameters[0])
	response, _ := parameterName(parameters[1])
	return requestParameter.Test(request) && responseParameter.Test(response)
}

// ExpressMajor is expressMajor: the Express major version, nil when unknown.
// perfmisc.ExpressDependency caches per *rule.Program and reads through its FS, so the program the engine is
// analysing answers; fileSystem is that program's own file system.
func ExpressMajor(fileSystem vfs.FS, program *compiler.Program, fileName string) *int {
	return perfmisc.ExpressDependency(rule.ProgramOf(program), fileName).Major
}

func loadsExpress(node *ast.Node, context *rule.Context) bool {
	switch node.Kind {
	case ast.KindImportDeclaration:
		specifier := node.ModuleSpecifier()
		return ast.IsStringLiteralLike(specifier) && specifier.Text() == expressModule
	case ast.KindExternalModuleReference:
		specifier := tsx.Unreparse(node.AsExternalModuleReference().Expression)
		return ast.IsStringLiteralLike(specifier) && specifier.Text() == expressModule
	case ast.KindCallExpression:
		if expressionOf(node).Kind != ast.KindImportKeyword {
			binding := coresyntaxast.ResolveRequiredModule(node, context.Checker)
			return binding != nil && binding.Module == expressModule
		}
		specifier := argumentAt(node, 0)
		return specifier != nil && ast.IsStringLiteralLike(specifier) && specifier.Text() == expressModule
	}
	return false
}

func importsExpress(sourceFile *ast.SourceFile, context *rule.Context) bool {
	// A file can register many routes. Whether require is shadowed depends on the current checker.
	byFile := expressImportsCache.InProgram(context.Program, func() map[*ast.SourceFile]bool {
		return map[*ast.SourceFile]bool{}
	})
	if known, ok := byFile[sourceFile]; ok {
		return known
	}
	found := false
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		found = loadsExpress(node, context)
		return found
	}, nil)
	byFile[sourceFile] = found
	return found
}

// The file imports express itself, or the receiver is typed by it.
func usesExpress(receiver *ast.Node, sourceFile *ast.SourceFile, context *rule.Context) bool {
	return importsExpress(sourceFile, context) || isPackageType(context, receiver, expressTypePackages, nil)
}

func checkRoute(node *ast.Node, context *rule.Context) {
	callee := skipOuterExpressions(expressionOf(node))
	if callee.Kind != ast.KindPropertyAccessExpression || !routeMethods[callee.Name().Text()] {
		return
	}
	var handlers []*ast.Node
	for _, argument := range astkit.Arguments(node) {
		if isAsyncFunctionArgument(argument) && looksLikeExpressHandler(argument) &&
			callbackAwaitContainment(argument, context, true) == containmentUnproven {
			handlers = append(handlers, argument)
		}
	}
	if len(handlers) == 0 {
		return
	}
	sourceFile := ast.GetSourceFileOfNode(node)
	if perfmisc.ProgramPatchesAsyncErrors(context.Program, sourceFile) {
		return
	}
	dependency := perfmisc.ExpressDependency(context.Program, sourceFile.FileName())
	// Fastify, Hono and Polka register `app.get(path, async (req, res) => ...)` too.
	if !dependency.Declared && !usesExpress(expressionOf(callee), sourceFile, context) {
		return
	}
	if dependency.Major != nil && *dependency.Major >= FIRST_EXPRESS_MAJOR_FORWARDING_REJECTIONS {
		return
	}
	reason := ""
	if dependency.Major == nil {
		reason = unknownExpressReason
	}
	for _, handler := range handlers {
		context.Report(handler, routeRule, routeMessage, reason, nil)
	}
}

func isCallbackTaker(callee *ast.Node) bool {
	if callee.Kind == ast.KindIdentifier {
		return timerFunctions[callee.Text()]
	}
	if callee.Kind != ast.KindPropertyAccessExpression {
		return false
	}
	method := callee.Name().Text()
	receiver := skipOuterExpressions(expressionOf(callee))
	if emitterMethods[method] {
		return true
	}
	if receiver.Kind != ast.KindIdentifier {
		return false
	}
	if method == "nextTick" {
		return receiver.Text() == "process"
	}
	if method == "schedule" {
		return cronReceiver.Test(receiver.Text())
	}
	return false
}

// A rejection inside a worker thread's message handler ends only that worker, and the parent's
// `error` event reports it. Swallowing it there would leave the parent waiting for a reply that
// never comes.
func isWorkerPortHandler(callee *ast.Node, context *rule.Context) bool {
	if callee.Kind != ast.KindPropertyAccessExpression || !emitterMethods[callee.Name().Text()] {
		return false
	}
	receiver := skipOuterExpressions(expressionOf(callee))
	return receiver.Kind == ast.KindIdentifier && receiver.Text() == "parentPort" && workerThreadsModule.Test(context.Text)
}

// `traverse.on(predicate, handler)` registers a visitor whose caller awaits it, not an event listener:
// an emitter names its event with a string or symbol, never a function.
func registersPredicate(node *ast.Node, callee *ast.Node, context *rule.Context) bool {
	if callee.Kind != ast.KindPropertyAccessExpression || !emitterMethods[callee.Name().Text()] || len(astkit.Arguments(node)) == 0 {
		return false
	}
	eventName := skipOuterExpressions(argumentAt(node, 0))
	if isArrowOrFunctionExpression(eventName) {
		return true
	}
	if context.Checker == nil {
		return false
	}
	return len(context.Checker.GetSignaturesOfType(context.Checker.GetTypeAtLocation(eventName), checker.SignatureKindCall)) > 0
}

func checkCallback(node *ast.Node, context *rule.Context) {
	callee := skipOuterExpressions(expressionOf(node))
	if !isCallbackTaker(callee) {
		return
	}
	hasAsyncArgument := false
	for _, argument := range astkit.Arguments(node) {
		if isAsyncFunctionArgument(argument) {
			hasAsyncArgument = true
			break
		}
	}
	if !hasAsyncArgument {
		return
	}
	if isWorkerPortHandler(callee, context) {
		return
	}
	if registersPredicate(node, callee, context) {
		return
	}
	testReason := ""
	executionContext := sharedmisc.ClassifyExecutionContext(context.FS(), ast.GetSourceFileOfNode(node), context.Program.TS)
	if executionContext.Runtime == sharedmisc.RuntimeTestFixture {
		testReason = "Runs in a test fixture rather than a production process."
	}
	for _, argument := range astkit.Arguments(node) {
		if !isAsyncFunctionArgument(argument) {
			continue
		}
		containment := callbackAwaitContainment(argument, context, false)
		if containment == containmentContained {
			continue
		}
		helperReason := ""
		switch containment {
		case containmentDeclared:
			helperReason = "The local helper declares a primitive result and catches failures, although a returned value is untyped."
		case containmentGuarded:
			helperReason = "The local helper handles the awaited rejection. Check argument evaluation, recovery code, and remaining callback work for independent failures."
		}
		message := callbackMessage
		if containment == containmentGuarded {
			message = GUARDED_CALLBACK_MESSAGE
		}
		reason := helperReason
		if reason == "" {
			reason = testReason
		}
		context.Report(argument, callbackRule, message, reason, nil)
	}
}

// Check is check.
func Check(node *ast.Node, context *rule.Context) {
	checkRoute(node, context)
	checkCallback(node, context)
}
