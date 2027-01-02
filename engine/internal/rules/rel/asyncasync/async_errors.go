// Package asyncasync holds the async reliability rules (unit R-rel-async-async).
package asyncasync

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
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
const callbackMessage = "This emitter, timer or scheduler may ignore the promise returned by its async callback. A rejection can go unhandled. Await returned work inside try/catch and handle or log the error."
const GUARDED_CALLBACK_MESSAGE = "The awaited helper handles rejections from the operation. Check the arguments, recovery code, and remaining callback work for a separate failure before adding a handler."
const unknownExpressReason = "The Express version could not be read from package.json; Express 5 forwards async rejections to the error middleware, so this only matters on Express 4."

var routeMethods = jskit.SetOf("get", "post", "put", "patch", "delete", "all", "use")
var emitterMethods = jskit.SetOf("on", "once", "addListener")
var timerFunctions = jskit.SetOf("setTimeout", "setInterval", "setImmediate", "queueMicrotask")
var cronReceiver = jsre.MustCompile(`^(?:cron|nodeCron)$`, "")
var requestParameter = jsre.MustCompile(`^_?req(?:uest)?$`, "")
var responseParameter = jsre.MustCompile(`^_?res(?:ponse)?$`, "")

const FIRST_EXPRESS_MAJOR_FORWARDING_REJECTIONS = 5
const expressModule = "express"

// Express's Application and Router types are declared in the serve-static-core typings, not in `express/`.
var expressTypePackages = []string{expressModule, "@types/express", "@types/express-serve-static-core"}

// The caches below are the module-level WeakMaps of the TypeScript, keyed by checker: one checker serves one program.
var helperContainmentCache = rule.NewKey[map[*ast.Node]helperContainment]("asyncasync.helperContainmentByChecker")
var handledRejections = rule.NewKey[*recoveryMemo]("asyncasync.handledRejections")
var containedCatches = rule.NewKey[*recoveryMemo]("asyncasync.containedCatches")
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
	// Calling an async generator creates an iterator without running its body.
	return isArrowOrFunctionExpression(node) && !hasAsteriskToken(node) && coresyntaxast.IsAsyncFunction(node)
}

func asyncCallbackAt(call *ast.Node, index int) *ast.Node {
	argument := argumentAt(call, index)
	if argument == nil {
		return nil
	}
	callback := skipOuterExpressions(argument)
	if !isAsyncFunctionArgument(callback) {
		return nil
	}
	return callback
}

// A catch handles failures in its try block. Its own handler and finally block can still fail.
func isCaught(awaitNode *ast.Node, owner *ast.Node, context *rule.Context, acceptRouteCatch bool) bool {
	if insideTry(awaitNode, owner, acceptRouteCatch) {
		return true
	}
	return ast.IsAwaitExpression(awaitNode) &&
		(awaitsPlainValue(awaitNode, context) || chainHandlesRejection(expressionOf(awaitNode), context))
}

// Omitted or nullish callbacks pass the earlier result through. A supplied callback can start a new rejection.
func chainHandlesRejection(expression *ast.Node, context *rule.Context) bool {
	call := skipOuterExpressions(expression)
	if call.Kind != ast.KindCallExpression {
		return false
	}
	callee := skipOuterExpressions(expressionOf(call))
	method, _ := coresyntaxast.StaticMemberName(callee)
	if !chainMethods[method] {
		return false
	}
	if method != "catch" && hasRejectionHandler(call, 0, context) && !handlesRejection(argumentAt(call, 0), context, nil) {
		return false
	}
	if method != "finally" {
		rejectionIndex := 0
		if method == "then" {
			rejectionIndex = 1
		}
		if hasRejectionHandler(call, rejectionIndex, context) {
			return handlesRejection(argumentAt(call, rejectionIndex), context, nil)
		}
	}
	return chainHandlesRejection(expressionOf(callee), context)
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

// Nearby calls often share a few helpers. Keep their completed results without
// retaining an entry for every one-off handler in the program.
const recentRecoveries = 4

type recoveryMemo struct {
	nodes   [recentRecoveries]*ast.Node
	results [recentRecoveries]bool
	next    int
}

func (memo *recoveryMemo) lookup(node *ast.Node) (bool, bool) {
	if memo != nil && node != nil {
		if index := slices.Index(memo.nodes[:], node); index >= 0 {
			return memo.results[index], true
		}
	}
	return false, false
}

func (memo *recoveryMemo) remember(node *ast.Node, result bool) {
	if memo != nil {
		memo.nodes[memo.next] = node
		memo.results[memo.next] = result
		memo.next = (memo.next + 1) % len(memo.nodes)
	}
}

// A reused syntax tree can resolve to different dependencies after a refresh.
// Keep only completed, argument-independent facts with the owning checker.
func recoveryFacts(context *rule.Context, key *rule.Key[*recoveryMemo]) *recoveryMemo {
	if context.Program == nil || context.Checker == nil || context.Program.Checker != context.Checker {
		return nil
	}
	return key.InProgram(context.Program, func() *recoveryMemo { return new(recoveryMemo) })
}

func handlesRejection(handler *ast.Node, context *rule.Context, seen map[*ast.Node]bool) bool {
	typeChecker := context.Checker
	value := skipOuterExpressions(handler)
	if value.Kind == ast.KindVoidExpression || isLiteralPrimitive(value, context) {
		return false
	}
	typ := typeChecker.GetTypeAtLocation(value)
	signatures := typeChecker.GetSignaturesOfType(typ, checker.SignatureKindCall)
	if typ.Flags()&checker.TypeFlagsAny == 0 && len(signatures) == 0 {
		return false
	}
	var helper *ast.Node
	if isArrowOrFunctionExpression(value) {
		helper = value
	} else {
		helper = stableLocalHelper(value, context)
	}
	if helper == nil || helper.Body() == nil {
		for _, signature := range signatures {
			if isThenable(typeChecker, typeChecker.GetReturnTypeOfSignature(signature)) {
				return false
			}
		}
		return true
	}
	if hasAsteriskToken(helper) {
		return true
	}
	if handled, known := seen[helper]; known {
		return handled
	}
	// A nested result can depend on an unfinished ancestor. Share only a
	// fresh search for a named helper. Inline callbacks rarely repeat.
	var completed *recoveryMemo
	if seen == nil && helper != value {
		completed = recoveryFacts(context, handledRejections)
		if handled, known := completed.lookup(helper); known {
			return handled
		}
	}
	if seen == nil {
		seen = make(map[*ast.Node]bool)
	}
	// A recursive edge cannot prove containment. Cache completed handlers for
	// sibling branches instead of copying the whole path on each descent.
	seen[helper] = false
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
			if !insideTry(node, helper, false) && rejectionPossible(expressionOf(node), context, seen) {
				return true
			}
		} else if node.Kind == ast.KindReturnStatement || (node == body && ast.IsExpression(node)) {
			var result *ast.Node
			if node.Kind == ast.KindReturnStatement {
				result = expressionOf(node)
			} else {
				result = node
			}
			if result != nil && rejectionPossible(result, context, seen) {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, escapes)
	}
	seen[helper] = !escapes(body)
	completed.remember(helper, seen[helper])
	return seen[helper]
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
	if call.Kind == ast.KindCallExpression {
		if name, _ := coresyntaxast.StaticMemberName(skipOuterExpressions(expressionOf(call))); name == "catch" {
			return call
		}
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
	member := (ast.IsPropertyAccessExpression(target) || ast.IsElementAccessExpression(target)) &&
		expressionOf(target).Kind == ast.KindThisKeyword
	if !member && target.Kind != ast.KindIdentifier {
		return nil
	}
	var symbol *ast.Symbol
	if member && ast.IsElementAccessExpression(target) {
		name, known := coresyntaxast.StaticMemberName(target)
		if !known {
			return nil
		}
		symbol = typeChecker.GetPropertyOfType(typeChecker.GetTypeAtLocation(expressionOf(target)), name)
	} else if member {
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
	method := skipOuterExpressions(expressionOf(call))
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

// A callback can reject through its own awaits, throws and returned promises, including a concise arrow body.
func callbackAwaitContainment(fn *ast.Node, context *rule.Context, route bool) helperContainment {
	found := containmentContained
	sawHelper := false
	var returns []*ast.Node
	observe := func(containment helperContainment) {
		if containment == containmentUnproven || containment == containmentDeclared || found == containmentContained {
			found = containment
		}
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found == containmentUnproven || (node != fn && ast.IsFunctionLike(node)) {
			return
		}
		if !route {
			switch {
			case ast.IsThrowStatement(node) && !insideTry(node, fn, false):
				found = containmentUnproven
				return
			case ast.IsReturnStatement(node) && node.Expression() != nil:
				returns = append(returns, expressionOf(node))
			case node == fn.Body() && ast.IsExpression(node):
				returns = append(returns, node)
			}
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
			observe(containment)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(fn.Body())
	for _, returned := range returns {
		if found == containmentUnproven {
			break
		}
		observe(callbackReturnContainment(skipOuterExpressions(returned), context, sawHelper))
	}
	return found
}

// A returned promise bypasses a surrounding catch. A return await is checked by the await visitor.
func callbackReturnContainment(value *ast.Node, context *rule.Context, sawHelper bool) helperContainment {
	if ast.IsAwaitExpression(value) {
		return containmentContained
	}
	typ := context.Checker.GetTypeAtLocation(value)
	if primitiveReturn(typ) {
		return containmentContained
	}
	if isStandardPromise(typ, context) {
		if isFulfilledPromise(value, context) || isResolveOnlyNewPromise(value, context) || chainHandlesRejection(value, context) {
			return containmentContained
		}
		return localHelperContainment(value, context)
	}
	// Keep stricter checks on recovery work when a helper is the only reason to suppress an unguarded await.
	if sawHelper && (returnedValueMayAdoptRejection(value, typ, context) || !inertReturnExpression(value, context)) {
		return containmentUnproven
	}
	return containmentContained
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

// A mixed-framework package may define its own get(path, handler). Only exclude
// the argument whose direct invocation the registration itself catches.
func caughtRouteArgument(node, callee *ast.Node, context *rule.Context) *ast.Node {
	method, _ := coresyntaxast.StaticMemberName(callee)
	receiver := context.Checker.GetTypeAtLocation(expressionOf(callee))
	member := context.Checker.GetPropertyOfType(receiver, method)
	registration := singleImplementation(member)
	if registration == nil || hasAsteriskToken(registration) || replacedByDecorator(member, context) {
		return nil
	}
	body := singleBranchStatement(registration.Body())
	if ast.IsExpressionStatement(body) || ast.IsReturnStatement(body) && body.Expression() != nil {
		body = expressionOf(body)
	}
	chain := skipOuterExpressions(body)
	if !ast.IsCallExpression(chain) {
		return nil
	}
	catch := skipOuterExpressions(expressionOf(chain))
	if name, _ := coresyntaxast.StaticMemberName(catch); name != "catch" {
		return nil
	}
	invocation := skipOuterExpressions(expressionOf(catch))
	if !ast.IsCallExpression(invocation) {
		return nil
	}
	target := calleeSymbol(invocation, context)
	if target == nil || len(target.Declarations) != 1 {
		return nil
	}
	parameters := tsx.Parameters(registration)
	index := slices.Index(parameters, target.Declarations[0])
	arguments := astkit.Arguments(node)
	if index < 0 || index >= len(arguments) || parameters[index].AsParameterDeclaration().DotDotDotToken != nil ||
		slices.ContainsFunc(arguments[:index], ast.IsSpreadElement) {
		return nil
	}
	if name, _ := parameterName(parameters[0]); name == "this" {
		return nil
	}
	if !chainHandlesRejection(chain, context) {
		return nil
	}
	for _, location := range []*ast.Node{node, registration} {
		assigned := assignedBindings(ast.GetSourceFileOfNode(location), context)
		if assigned[member] || assigned[receiver.Symbol()] {
			return nil
		}
	}
	return skipOuterExpressions(arguments[index])
}

func checkRoute(node, callee *ast.Node, context *rule.Context) {
	var handlers []*ast.Node
	for _, argument := range astkit.Arguments(node) {
		handler := skipOuterExpressions(argument)
		if isAsyncFunctionArgument(handler) && looksLikeExpressHandler(handler) &&
			callbackAwaitContainment(handler, context, true) == containmentUnproven {
			handlers = append(handlers, handler)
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
	caught := caughtRouteArgument(node, callee, context)
	for _, handler := range handlers {
		if handler == caught {
			continue
		}
		context.Report(handler, routeRule, routeMessage, reason, nil)
	}
}

func isTimerOrTick(callee *ast.Node, method string, context *rule.Context) bool {
	if callee.Kind == ast.KindIdentifier {
		if timerFunctions[callee.Text()] && coresyntaxast.IsUnshadowedGlobal(callee, callee.Text(), context.Checker) {
			return true
		}
	} else {
		receiver := skipOuterExpressions(expressionOf(callee))
		if method == "nextTick" && coresyntaxast.IsUnshadowedGlobal(receiver, "process", context.Checker) {
			return true
		}
		if timerFunctions[method] && (coresyntaxast.IsUnshadowedGlobal(receiver, "globalThis", context.Checker) ||
			coresyntaxast.IsUnshadowedGlobal(receiver, "window", context.Checker) ||
			coresyntaxast.IsUnshadowedGlobal(receiver, "global", context.Checker)) {
			return true
		}
	}
	// node:timers/promises accepts a value to resolve, even when that value is a function.
	binding := coresyntaxast.ImportedMember(callee, context.Checker)
	if binding == nil || binding.Exported == nil {
		return false
	}
	switch binding.Module {
	case "node:timers", "timers":
		return timerFunctions[*binding.Exported]
	case "node:process", "process":
		return *binding.Exported == "nextTick"
	}
	return false
}

// Timers pass trailing arguments through as data. Emitters and cron take their callback after the event or schedule.
func registeredCallback(node, callee *ast.Node, method string, context *rule.Context) *ast.Node {
	if method != "" {
		receiver := skipOuterExpressions(expressionOf(callee))
		if emitterMethods[method] || (method == "schedule" && ast.IsIdentifier(receiver) && cronReceiver.Test(receiver.Text())) {
			return asyncCallbackAt(node, 1)
		}
		if method != "nextTick" && !timerFunctions[method] {
			return nil
		}
	} else if callee.Kind != ast.KindIdentifier {
		return nil
	}
	callback := asyncCallbackAt(node, 0)
	if callback == nil || !isTimerOrTick(callee, method, context) {
		return nil
	}
	return callback
}

// A rejection inside a worker thread's message handler ends only that worker, and the parent's
// `error` event reports it. Swallowing it there would leave the parent waiting for a reply that
// never comes.
func isWorkerPortHandler(callee *ast.Node, context *rule.Context) bool {
	receiver := skipOuterExpressions(expressionOf(callee))
	if !ast.IsIdentifier(receiver) || receiver.Text() != "parentPort" {
		return false
	}
	binding := coresyntaxast.ImportedMember(receiver, context.Checker)
	if binding != nil {
		return binding.Exported != nil && *binding.Exported == "parentPort" && workerThreadsModule(binding.Module)
	}
	return ambientWorkerPort(receiver, context)
}

func workerThreadsModule(module string) bool {
	return module == "worker_threads" || module == "node:worker_threads"
}

// Projects without Node typings may declare require in the worker source.
// Accept that ambient declaration, but never a runtime replacement or parameter.
func ambientWorkerPort(receiver *ast.Node, context *rule.Context) bool {
	symbol := context.Checker.GetSymbolAtLocation(receiver)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return false
	}
	element := symbol.Declarations[0]
	if !ast.IsBindingElement(element) || !ast.IsObjectBindingPattern(element.Parent) ||
		element.PropertyName() != nil || element.AsBindingElement().DotDotDotToken != nil || element.Initializer() != nil {
		return false
	}
	variable := element.Parent.Parent
	if !ast.IsVariableDeclaration(variable) || variable.Initializer() == nil || !coresyntaxast.IsImmutableVariable(variable) {
		return false
	}
	call := skipOuterExpressions(variable.Initializer())
	if !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) || call.Expression().Text() != "require" {
		return false
	}
	args := astkit.Arguments(call)
	if len(args) != 1 || !ast.IsStringLiteralLike(args[0]) || !workerThreadsModule(args[0].Text()) {
		return false
	}
	loader := context.Checker.GetSymbolAtLocation(call.Expression())
	return loader != nil && len(loader.Declarations) == 1 && loader.Declarations[0].LoadFlags()&ast.NodeFlagsAmbient != 0
}

// Probot awaits its webhook handlers. An ordinary emitter with the same event names
// still ignores callback results, so trace the receiver to the package export.
func isProbotRegistration(callee *ast.Node, context *rule.Context) bool {
	receiver := skipOuterExpressions(expressionOf(callee))
	if !ast.IsIdentifier(receiver) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(receiver)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return false
	}
	declaration := symbol.Declarations[0]
	var target *ast.Node
	switch declaration.Kind {
	case ast.KindParameter:
		annotation := tsx.DeclaredType(declaration)
		if annotation == nil || annotation.Kind != ast.KindTypeReference {
			return false
		}
		target = annotation.AsTypeReferenceNode().TypeName
	case ast.KindVariableDeclaration:
		if !coresyntaxast.IsImmutableVariable(declaration) || declaration.Initializer() == nil ||
			!ast.IsNewExpression(declaration.Initializer()) {
			return false
		}
		target = declaration.Initializer().Expression()
	default:
		return false
	}
	binding := coresyntaxast.ResolveImportedBinding(target, context.Checker, nil)
	return binding != nil && binding.Module == "probot" && binding.Exported != nil && *binding.Exported == "Probot"
}

// `traverse.on(predicate, handler)` registers a visitor whose caller awaits it, not an event listener:
// an emitter names its event with a string or symbol, never a function.
func registersPredicate(node *ast.Node, context *rule.Context) bool {
	eventName := skipOuterExpressions(argumentAt(node, 0))
	if isArrowOrFunctionExpression(eventName) {
		return true
	}
	if context.Checker == nil {
		return false
	}
	return len(context.Checker.GetSignaturesOfType(context.Checker.GetTypeAtLocation(eventName), checker.SignatureKindCall)) > 0
}

// unhandledInCallback proves the failure: the callback waits for an operation that can reject, or for code its
// caller supplied, and nothing around it catches.
func unhandledInCallback(registration *ast.Node, method string, callback *ast.Node, context *rule.Context) bool {
	if uncaughtRejection(nil, callback, context, newRejectionSearch()) ||
		(emitterMethods[method] && unguardedSignalShutdown(registration, callback, context)) {
		return true
	}
	return containsCall(callback.Body(), func(call *ast.Node) bool {
		await := tsx.Parent(sharedmisc.OutermostExpression(call))
		return ast.IsAwaitExpression(await) && suppliedCallback(call, context) && !insideTry(await, callback, false)
	})
}

// receivesRejection reports a registration that deals with the failure itself: a project method named `on` that
// catches around its listeners, or a `beforeExit` handler, whose process is ending anyway.
func receivesRejection(node *ast.Node, method string, context *rule.Context) bool {
	if !emitterMethods[method] {
		return false
	}
	if event := argumentAt(node, 0); ast.IsStringLiteralLike(event) && event.Text() == "beforeExit" {
		return true
	}
	registration := calleeImplementation(node, context)
	return registration != nil && handlesFailures(registration.Body())
}

func handlesFailures(node *ast.Node) bool {
	if node.Kind == ast.KindTryStatement && node.AsTryStatement().CatchClause != nil {
		return true
	}
	if ast.IsCallExpression(node) {
		if name, _ := coresyntaxast.StaticMemberName(skipOuterExpressions(expressionOf(node))); name == "catch" {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, handlesFailures)
}

// hostIgnoresResult rules out a hook that uses the promise. A declared callback type settles it: only a void result is
// dropped. An untyped registration is withheld when the callback is written for such a hook.
func hostIgnoresResult(method string, callback *ast.Node, context *rule.Context) bool {
	if !emitterMethods[method] && method != "schedule" {
		return true
	}
	var types []*checker.Type
	if declared := context.Checker.GetContextualType(callback, checker.ContextFlagsNone); declared != nil {
		// A scheduler can accept either a task callback or a script path.
		// The union itself has no call signature, but the task can consume a promise.
		types = []*checker.Type{declared}
		if method == "schedule" && declared.IsUnion() {
			types = declared.Types()
		}
	}
	hasSignature := false
	for _, candidate := range types {
		for _, signature := range context.Checker.GetSignaturesOfType(candidate, checker.SignatureKindCall) {
			hasSignature = true
			result := context.Checker.GetReturnTypeOfSignature(signature)
			if result.Flags()&(checker.TypeFlagsVoid|checker.TypeFlagsUndefined) == 0 {
				return false
			}
		}
	}
	if hasSignature || method == "schedule" {
		return true
	}
	return !slices.ContainsFunc(callback.Parameters(), func(parameter *ast.Node) bool {
		name := parameter.Name()
		return ast.IsIdentifier(name) && (name.Text() == "next" || name.Text() == "done")
	}) && !returnsSomething(callback.Body())
}

func checkCallback(node, callee *ast.Node, method string, context *rule.Context) {
	callback := registeredCallback(node, callee, method, context)
	if callback == nil {
		return
	}
	if emitterMethods[method] && (isWorkerPortHandler(callee, context) || registersPredicate(node, context) ||
		(method == "on" && isProbotRegistration(callee, context))) {
		return
	}
	proofOnly := context.Scan.ProofOnly(callbackRule)
	if proofOnly && !unhandledInCallback(node, method, callback, context) {
		return
	}
	containment := callbackAwaitContainment(callback, context, false)
	if containment == containmentContained {
		return
	}
	message, reason := callbackMessage, ""
	switch containment {
	case containmentDeclared:
		reason = "The local helper declares a primitive result and catches failures, although a returned value is untyped."
	case containmentGuarded:
		message = GUARDED_CALLBACK_MESSAGE
		reason = "The local helper handles the awaited rejection. Check argument evaluation, recovery code, and remaining callback work for independent failures."
	default:
		executionContext := sharedmisc.ClassifyExecutionContext(context.FS(), ast.GetSourceFileOfNode(node), context.Program.TS)
		if executionContext.Runtime == sharedmisc.RuntimeTestFixture {
			reason = "Runs in a test fixture rather than a production process."
		}
	}
	var details *rule.Object
	if containment == containmentUnproven && reason == "" && (proofOnly || unhandledInCallback(node, method, callback, context)) &&
		!receivesRejection(node, method, context) && hostIgnoresResult(method, callback, context) {
		details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.DroppedCallback)
	}
	context.Report(callback, callbackRule, message, reason, details)
}

// Check is check.
func Check(node *ast.Node, context *rule.Context) {
	callee := skipOuterExpressions(expressionOf(node))
	method, _ := coresyntaxast.StaticMemberName(callee)
	if routeMethods[method] {
		checkRoute(node, callee, context)
		return
	}
	checkCallback(node, callee, method, context)
}
