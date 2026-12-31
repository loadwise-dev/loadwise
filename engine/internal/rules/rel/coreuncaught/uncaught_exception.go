package coreuncaught

// A process that keeps running after an uncaught exception is in an unknown state
// (half-written data, leaked handles), so the handler has to end the process.
import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/rel"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	// Splits gracefulShutdown, EXIT_NOW or #shutdown into their words.
	nameWordBoundary    = jsre.MustCompile(`(?<=[a-z0-9])(?=[A-Z])|(?<=[A-Z])(?=[A-Z][a-z])|[_$#]+`, "")
	promiseReactionName = jsre.MustCompile(`^(?:then|catch|finally)$`, "")
	timerCallName       = jsre.MustCompile(`^set(?:Timeout|Interval|Immediate)$`, "")
	// These callbacks run after the surrounding try block, so an enclosing catch cannot see them.
	deferredCallName = jsre.MustCompile(`^(?:setTimeout|setInterval|setImmediate|nextTick|queueMicrotask|then|catch|finally|on|once)$`, "")
)

const uncaughtExceptionRule = "uncaught-exception-continues"

// The process module bound by import or require. Any import from the module named process also counts.
func isProcessModule(identifier *ast.Node, typeChecker *checker.Checker) bool {
	binding := coresyntaxast.ResolveImportedBinding(identifier, typeChecker, nil)
	return binding != nil && binding.Module == "process" &&
		(binding.Exported != nil && (*binding.Exported == "*" || *binding.Exported == "default") || identifier.Text() == "process")
}

// A local variable of that name is some other object.
func isProcessReference(node *ast.Node, typeChecker *checker.Checker) bool {
	expression := sharedmisc.UnwrapExpression(node)
	return ast.IsIdentifier(expression) && (coresyntaxast.IsUnshadowedGlobal(expression, "process", typeChecker) || isProcessModule(expression, typeChecker))
}

func isProcessListenerCall(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	method, _ := coresyntaxast.StaticMemberName(callee)
	switch method {
	case "on", "once", "addListener", "prependListener", "prependOnceListener":
	default:
		return false
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return false
	}
	event := sharedmisc.UnwrapExpression(arguments[0])
	return ast.IsStringLiteralLike(event) && event.Text() == "uncaughtException" && isProcessReference(callee.Expression(), typeChecker)
}

func isExitCodeAssignment(node *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsBinaryExpression(node) || node.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	target := sharedmisc.UnwrapExpression(node.AsBinaryExpression().Left)
	name, _ := coresyntaxast.StaticMemberName(target)
	return name == "exitCode" && isProcessReference(target.Expression(), typeChecker)
}

// Assigning undefined, void 0 or null clears the exit status instead of setting one.
func clearsExitCode(assignment *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(assignment.AsBinaryExpression().Right)
	return value.Kind == ast.KindNullKeyword || ast.IsVoidExpression(value) || coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker)
}

func calleeName(call *ast.Node) string {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if ast.IsIdentifier(callee) {
		return callee.Text()
	}
	// this.#shutdown() names its method with a private identifier.
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text()
	}
	name, _ := coresyntaxast.StaticMemberName(callee)
	return name
}

// An imported exit names the process export, whatever the local name.
func processExport(call *ast.Node, typeChecker *checker.Checker) *string {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if ast.IsIdentifier(callee) {
		if binding := coresyntaxast.ResolveImportedBinding(callee, typeChecker, nil); binding != nil && binding.Module == "process" {
			return binding.Exported
		}
	}
	return nil
}

// Include adjacent pairs because shutDown and SHUT_DOWN split one word in two.
func nameWords(name string) []string {
	words := nameWordBoundary.Split(name)
	for index, word := range words {
		words[index] = jskit.ToLowerCase(word)
	}
	for index, count := 1, len(words); index < count; index++ {
		words = append(words, words[index-1]+words[index])
	}
	return words
}

func isShutdownCall(call *ast.Node, context *rule.Context) bool {
	var name string
	if exported := processExport(call, context.Checker); exported != nil {
		name = *exported
	} else {
		name = calleeName(call)
	}
	// Cancelling an individual operation does not initiate process shutdown.
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if name == "abort" && (ast.IsPropertyAccessExpression(callee) || ast.IsElementAccessExpression(callee)) &&
		isAbortController(sharedmisc.UnwrapExpression(callee.Expression()), context) {
		return false
	}
	if jskit.ToLowerCase(name) == "crash" {
		return true
	}
	// Whole words only, so reportCrash, recordStopwatch and element.closest do not count.
	for _, word := range nameWords(name) {
		switch word {
		case "exit", "shutdown", "terminate", "abort", "kill", "stop", "close", "destroy":
			return true
		}
	}
	return false
}

// Written in the handler itself, `server.close()` is its way to shut down. In a helper the same words mostly close a
// file, a dialog or a tracer, so only an exit on any object or a function named after the end of the process counts.
func namesProcessEnd(call *ast.Node) bool {
	isFunction := ast.IsIdentifier(sharedmisc.UnwrapExpression(call.Expression()))
	words := nameWords(calleeName(call))
	if slices.Contains(words, "on") || slices.Contains(words, "before") {
		return false
	}
	return slices.ContainsFunc(words, func(word string) bool {
		switch word {
		case "exit":
			return true
		case "shutdown", "terminate", "abort", "crash":
			return isFunction
		}
		return false
	})
}

// runsOnEveryCall reports code of a helper that no branch, loop or catch clause guards. A helper that exits only for
// some errors leaves the process running after the others.
func runsOnEveryCall(node *ast.Node) bool {
	for child, parent := node, tsx.Parent(node); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsFunctionLike(child) && !ast.IsCallExpression(parent) {
			return true
		}
		switch parent.Kind {
		case ast.KindIfStatement, ast.KindConditionalExpression, ast.KindCaseClause, ast.KindDefaultClause, ast.KindCatchClause,
			ast.KindForStatement, ast.KindForInStatement, ast.KindForOfStatement, ast.KindWhileStatement:
			return false
		case ast.KindBinaryExpression:
			if ast.IsLogicalOrCoalescingBinaryOperator(parent.AsBinaryExpression().OperatorToken.Kind) {
				return false
			}
		}
	}
	return true
}

// isAbortController reports whether receiver is the platform's AbortController.
func isAbortController(receiver *ast.Node, context *rule.Context) bool {
	if ast.IsNewExpression(receiver) && coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(receiver.Expression()), "AbortController", context.Checker) {
		return true
	}
	symbol := context.Checker.GetTypeAtLocation(receiver).Symbol()
	if symbol == nil || symbol.Name != "AbortController" {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(declaration)) {
			return true
		}
	}
	return false
}

// A function inside the handler only runs when called or handed to a call, not when merely declared or stored.
func isDormantFunction(node *ast.Node) bool {
	if !ast.IsFunctionLike(node) {
		return false
	}
	parent := tsx.Parent(sharedmisc.OutermostExpression(node))
	return !ast.IsCallExpression(parent) && !ast.IsNewExpression(parent)
}

// Later arguments such as setTimeout(callback, delay, data) are data.
func callbackArguments(call *ast.Node, name string) []*ast.Node {
	arguments := tsx.Arguments(call)
	switch name {
	case "then":
		return arguments[:min(2, len(arguments))]
	case "on", "once":
		return arguments[min(1, len(arguments)):min(2, len(arguments))]
	}
	return arguments[:min(1, len(arguments))]
}

// Preserve existing dot-call handling. Bracket calls need evidence that the member is a Promise method.
func deferredCallbackName(call *ast.Node, context *rule.Context) string {
	name := calleeName(call)
	if !deferredCallName.Test(name) {
		return ""
	}
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsElementAccessExpression(callee) || !promiseReactionName.Test(name) {
		return name
	}
	receiverType := context.Checker.GetTypeAtLocation(tsx.Unreparse(callee.Expression()))
	if member := context.Checker.GetPropertyOfType(receiverType, name); member != nil {
		for _, declaration := range member.Declarations {
			owner := tsx.Parent(declaration)
			if ast.IsInterfaceDeclaration(owner) && owner.Name().Text() == "Promise" && reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(declaration)) {
				return name
			}
		}
	}
	return ""
}

// A Promise executor's throw becomes a rejection instead of leaving the handler.
func isPromiseExecutor(node *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsFunctionLike(node) {
		return false
	}
	creation := tsx.Parent(sharedmisc.OutermostExpression(node))
	if !ast.IsNewExpression(creation) {
		return false
	}
	constructor := sharedmisc.UnwrapExpression(creation.Expression())
	if coresyntaxast.IsUnshadowedGlobal(constructor, "Promise", typeChecker) {
		return true
	}
	binding := coresyntaxast.ResolveImportedBinding(constructor, typeChecker, nil)
	return binding != nil && binding.Module == "bluebird" && binding.Exported != nil && (*binding.Exported == "default" || *binding.Exported == "*")
}

// A conditional return leaves a path for the original throw to escape the handler.
func finallyReturns(statement *ast.Node, typeChecker *checker.Checker) bool {
	if statement == nil {
		return false
	}
	if ast.IsReturnStatement(statement) {
		return true
	}
	if ast.IsBlock(statement) {
		return slices.ContainsFunc(tsx.Statements(statement), func(child *ast.Node) bool { return finallyReturns(child, typeChecker) })
	}
	if !ast.IsIfStatement(statement) {
		return false
	}
	branch := statement.AsIfStatement()
	if coresyntaxast.StaticFalsy(branch.Expression, typeChecker) {
		return finallyReturns(branch.ElseStatement, typeChecker)
	}
	return finallyReturns(branch.ThenStatement, typeChecker) && (isTruthyLiteral(branch.Expression, typeChecker) || finallyReturns(branch.ElseStatement, typeChecker))
}

// A let or var may have been reassigned, so its initializer is not trustworthy.
func isMutableVariable(declaration *ast.Node) bool {
	if declaration == nil || !ast.IsVariableDeclaration(declaration) {
		return false
	}
	// A const declaration's list carries the flag.
	parent := tsx.Parent(declaration)
	return !ast.IsVariableDeclarationList(parent) || parent.Flags&ast.NodeFlagsConst == 0
}

func functionOf(declaration *ast.Node) *ast.Node {
	if declaration == nil || ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
		return nil
	}
	if ast.IsFunctionDeclaration(declaration) || ast.IsMethodDeclaration(declaration) {
		return declaration
	}
	if ast.IsVariableDeclaration(declaration) || ast.IsPropertyAssignment(declaration) {
		initializer := tsx.Unreparse(declaration.Initializer())
		if initializer != nil && (ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer)) {
			return initializer
		}
	}
	return nil
}

// Read helpers of the handler's own file at their call site, so that an exit or a rethrow inside them counts.
func localFunction(expression, handler *ast.Node, typeChecker *checker.Checker) *ast.Node {
	callee := sharedmisc.UnwrapExpression(expression)
	if !ast.IsIdentifier(callee) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(callee)
	if symbol == nil || isMutableVariable(symbol.ValueDeclaration) {
		return nil
	}
	target := functionOf(symbol.ValueDeclaration)
	if target != nil && ast.GetSourceFileOfNode(target) == ast.GetSourceFileOfNode(handler) {
		return target
	}
	return nil
}

// -1 parses as a sign applied to a literal. A plus sign on a BigInt throws, so it yields no value.
func isSignedNumberLiteral(value *ast.Node) bool {
	if !ast.IsPrefixUnaryExpression(value) {
		return false
	}
	unary := value.AsPrefixUnaryExpression()
	operand := tsx.Unreparse(unary.Operand)
	if unary.Operator == ast.KindMinusToken {
		return ast.IsNumericLiteral(operand) || ast.IsBigIntLiteral(operand)
	}
	return unary.Operator == ast.KindPlusToken && ast.IsNumericLiteral(operand)
}

func isNonNullishLiteral(value *ast.Node) bool {
	return isSignedNumberLiteral(value) || ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value) || ast.IsBigIntLiteral(value) ||
		value.Kind == ast.KindTrueKeyword || value.Kind == ast.KindFalseKeyword
}

func isTruthyLiteral(value *ast.Node, typeChecker *checker.Checker) bool {
	literal := sharedmisc.UnwrapExpression(value)
	return isNonNullishLiteral(literal) && !coresyntaxast.StaticFalsy(literal, typeChecker)
}

// Only prune branches whose condition is statically known, and always visit the condition itself.
func skipsExitCodeOperand(node *ast.Node, typeChecker *checker.Checker) bool {
	parent := tsx.Parent(node)
	if ast.IsConditionalExpression(parent) {
		conditional := parent.AsConditionalExpression()
		return node == tsx.Unreparse(conditional.WhenTrue) && coresyntaxast.StaticFalsy(conditional.Condition, typeChecker) ||
			node == tsx.Unreparse(conditional.WhenFalse) && isTruthyLiteral(conditional.Condition, typeChecker)
	}
	if !ast.IsBinaryExpression(parent) || tsx.Unreparse(parent.AsBinaryExpression().Right) != node {
		return false
	}
	binary := parent.AsBinaryExpression()
	left := sharedmisc.UnwrapExpression(binary.Left)
	switch binary.OperatorToken.Kind {
	case ast.KindAmpersandAmpersandToken:
		return coresyntaxast.StaticFalsy(left, typeChecker)
	case ast.KindBarBarToken:
		return isTruthyLiteral(left, typeChecker)
	case ast.KindQuestionQuestionToken:
		return isNonNullishLiteral(left)
	}
	return false
}

// Promise.resolve of a primitive is already fulfilled. Objects may require thenable assimilation.
func isFulfilledPromiseReaction(call *ast.Node, typeChecker *checker.Checker) bool {
	then := sharedmisc.UnwrapExpression(call.Expression())
	if len(tsx.Arguments(call)) != 1 || (!ast.IsPropertyAccessExpression(then) && !ast.IsElementAccessExpression(then)) {
		return false
	}
	if name, _ := coresyntaxast.StaticMemberName(then); name != "then" {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(then.Expression())
	if !ast.IsCallExpression(receiver) || len(tsx.Arguments(receiver)) > 1 {
		return false
	}
	resolve := sharedmisc.UnwrapExpression(receiver.Expression())
	if !ast.IsPropertyAccessExpression(resolve) && !ast.IsElementAccessExpression(resolve) {
		return false
	}
	if name, _ := coresyntaxast.StaticMemberName(resolve); name != "resolve" ||
		!coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(resolve.Expression()), "Promise", typeChecker) {
		return false
	}
	arguments := tsx.Arguments(receiver)
	if len(arguments) == 0 {
		return true
	}
	value := sharedmisc.UnwrapExpression(arguments[0])
	return isNonNullishLiteral(value) || value.Kind == ast.KindNullKeyword || coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker)
}

// A throw counts only when it leaves the handler. The last write to process.exitCode decides whether a status stays.
func endsOrRethrows(handler *ast.Node, context *rule.Context) (result, known bool) {
	typeChecker := context.Checker
	ends, exitCodeRetained := false, false
	visitedSwallowedHelpers := make(map[*ast.Node]bool)
	visitedEscapingHelpers := make(map[*ast.Node]bool)
	type microtask struct {
		callback        *ast.Node
		callSites       []*ast.Node
		inExitCodeValue bool
		swallowed       bool
		runsLater       bool
	}
	var pendingMicrotasks []microtask
	// A timer, an unmodeled callback or code resumed after await behind queued work may run after
	// the whole queue, so a status it sets can outlast a queued clear that is replayed after it.
	runsLater := false
	var scheduler string
	setsStatusLater, drainingQueue, queueClearsStatus := false, false, false
	// The source span bounds the cost of repeated nested registrations without capping shallow siblings.
	source := ast.GetSourceFileOfNode(handler).Text()
	nestedMicrotaskBudget := tsx.UTF16Len(source[handler.Pos():handler.End()])
	nestedMicrotasks := 0
	queueComplete := true
	var microtaskCallSites []*ast.Node
	queuedCallbackKind := func(call *ast.Node) string {
		if coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(call.Expression()), "queueMicrotask", typeChecker) {
			return "microtask"
		}
		if isFulfilledPromiseReaction(call, typeChecker) {
			return "promise"
		}
		return ""
	}
	enqueueMicrotask := func(call *ast.Node, inExitCodeValue, swallowed bool) {
		arguments := tsx.Arguments(call)
		if len(arguments) == 0 || slices.Contains(microtaskCallSites, call) {
			return
		}
		callback := sharedmisc.UnwrapExpression(arguments[0])
		if !ast.IsFunctionLike(callback) {
			callback = localFunction(callback, handler, typeChecker)
		}
		if callback == nil {
			return
		}
		if len(microtaskCallSites) > 0 {
			if nestedMicrotasks >= nestedMicrotaskBudget {
				queueComplete = false
				return
			}
			nestedMicrotasks++
		}
		callSites := append(slices.Clone(microtaskCallSites), call)
		pendingMicrotasks = append(pendingMicrotasks, microtask{callback, callSites, inExitCodeValue, swallowed, runsLater})
	}
	// Lateness gained inside a function, by being scheduled or by awaiting, ends with that function.
	withinFunction := func(scheduledBy string, walk func()) {
		callerRunsLater, callerScheduler := runsLater, scheduler
		if scheduledBy != "" {
			scheduler = scheduledBy
			// nextTick runs before queued microtasks unless a microtask registers it.
			runsLater = runsLater || scheduledBy != "nextTick" || drainingQueue
		}
		walk()
		runsLater, scheduler = callerRunsLater, callerScheduler
	}
	recordExitCodeWrite := func(assignment *ast.Node) {
		setsStatus := !clearsExitCode(assignment, typeChecker)
		if setsStatus && !coreresource.Within(assignment, handler) && !runsOnEveryCall(assignment) {
			return
		}
		exitCodeRetained = setsStatus
		if exitCodeRetained {
			setsStatusLater = setsStatusLater || runsLater
		} else if drainingQueue {
			queueClearsStatus = true
			// A timer registered from the queue fires after the earlier ones, so its clear replaces their status.
			if timerCallName.Test(scheduler) {
				setsStatusLater = false
			}
		}
	}
	var visit func(node *ast.Node, swallowed, inExitCodeValue bool)
	visitChildren := func(node *ast.Node, swallowed, inExitCodeValue bool) {
		tsx.ForEachChild(node, func(child *ast.Node) {
			var callbackName string
			if ast.IsFunctionLike(child) {
				callback := sharedmisc.OutermostExpression(child)
				if call := tsx.Parent(callback); ast.IsCallExpression(call) {
					callbackName = deferredCallbackName(call, context)
					if callbackName != "" && !slices.Contains(callbackArguments(call, callbackName), callback) {
						return
					}
				}
			}
			// The inline function is evaluated now but its body only runs from the queue.
			if ast.IsCallExpression(node) {
				arguments := tsx.Arguments(node)
				if len(arguments) > 0 && tsx.Unreparse(arguments[0]) == child && queuedCallbackKind(node) != "" && ast.IsFunctionLike(sharedmisc.UnwrapExpression(arguments[0])) {
					return
				}
			}
			walk := func() {
				visit(child, isPromiseExecutor(child, typeChecker) || promiseReactionName.Test(callbackName) ||
					coresyntaxast.IsAsyncFunction(child) || (swallowed && callbackName == ""), inExitCodeValue)
			}
			if ast.IsFunctionLike(child) {
				withinFunction(callbackName, walk)
			} else {
				walk()
			}
		})
	}
	visitHelper := func(helper *ast.Node, swallowed, inExitCodeValue bool, scheduledBy string) {
		helperSwallowsThrows := swallowed || coresyntaxast.IsAsyncFunction(helper)
		visitedHelpers := visitedEscapingHelpers
		if helperSwallowsThrows {
			visitedHelpers = visitedSwallowedHelpers
		}
		if visitedHelpers[helper] {
			return
		}
		visitedHelpers[helper] = true
		withinFunction(scheduledBy, func() { visitChildren(helper, helperSwallowsThrows, inExitCodeValue) })
	}
	visitScheduledHelpers := func(call *ast.Node, inExitCodeValue bool) {
		if queuedKind := queuedCallbackKind(call); queuedKind != "" {
			enqueueMicrotask(call, inExitCodeValue, queuedKind == "promise")
			return
		}
		name := deferredCallbackName(call, context)
		if name == "" {
			return
		}
		// A named function handed to a scheduler runs later, like an inline callback.
		for _, argument := range callbackArguments(call, name) {
			if scheduled := localFunction(argument, handler, typeChecker); scheduled != nil {
				visitHelper(scheduled, promiseReactionName.Test(name), inExitCodeValue, name)
			}
		}
	}
	visit = func(node *ast.Node, swallowed, inExitCodeValue bool) {
		if ends || isDormantFunction(node) || (inExitCodeValue && skipsExitCodeOperand(node, typeChecker)) {
			return
		}
		switch {
		case ast.IsThrowStatement(node) && !swallowed && (coreresource.Within(node, handler) || runsOnEveryCall(node)):
			ends = true
		case isExitCodeAssignment(node, typeChecker):
			visit(tsx.Unreparse(node.AsBinaryExpression().Right), swallowed, true)
			if !ends {
				recordExitCodeWrite(node)
			}
		case ast.IsCallExpression(node) && isShutdownCall(node, context) && (coreresource.Within(node, handler) || namesProcessEnd(node) && runsOnEveryCall(node)):
			ends = true
		case ast.IsTryStatement(node):
			statement := node.AsTryStatement()
			cancelsThrow := finallyReturns(statement.FinallyBlock, typeChecker)
			visit(statement.TryBlock, swallowed || cancelsThrow || statement.CatchClause != nil, inExitCodeValue)
			if statement.CatchClause != nil {
				visit(statement.CatchClause, swallowed || cancelsThrow, inExitCodeValue)
			}
			if statement.FinallyBlock != nil {
				visit(statement.FinallyBlock, swallowed, inExitCodeValue)
			}
		default:
			if ast.IsCallExpression(node) {
				visitScheduledHelpers(node, inExitCodeValue)
			}
			visitChildren(node, swallowed, inExitCodeValue)
			if ast.IsAwaitExpression(node) {
				runsLater = runsLater || len(pendingMicrotasks) > 0 || scheduler != ""
			}
			if !ends && ast.IsCallExpression(node) {
				if callee := localFunction(node.Expression(), handler, typeChecker); callee != nil {
					visitHelper(callee, swallowed, inExitCodeValue, "")
				}
			}
		}
	}
	// An async function turns a throw into a rejected promise instead of letting it escape.
	visitChildren(handler, coresyntaxast.IsAsyncFunction(handler), false)
	// Queued microtasks run after synchronous writes, including tasks enqueued while draining the queue.
	drainingQueue = true
	for index := 0; index < len(pendingMicrotasks) && !ends; index++ {
		queued := pendingMicrotasks[index]
		microtaskCallSites = queued.callSites
		runsLater, scheduler = queued.runsLater, ""
		clear(visitedSwallowedHelpers)
		clear(visitedEscapingHelpers)
		visitHelper(queued.callback, queued.swallowed, queued.inExitCodeValue, "")
	}
	if ends {
		return true, true
	}
	orderUnknown := !exitCodeRetained && setsStatusLater && queueClearsStatus
	return exitCodeRetained, queueComplete && !orderUnknown
}

// Read an inline function, named function, method or property when its declaration is available.
func handlerBody(handler *ast.Node, typeChecker *checker.Checker) *ast.Node {
	expression := sharedmisc.UnwrapExpression(handler)
	if ast.IsArrowFunction(expression) || ast.IsFunctionExpression(expression) {
		return expression
	}
	if !ast.IsIdentifier(expression) && !ast.IsPropertyAccessExpression(expression) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(expression)
	if symbol == nil || isMutableVariable(symbol.ValueDeclaration) {
		return nil
	}
	return functionOf(symbol.ValueDeclaration)
}

// loggingMembers only record what happened; none of them stops the process or tells a supervisor to.
var loggingMembers = map[string]bool{
	"log": true, "error": true, "warn": true, "info": true, "fatal": true, "debug": true, "trace": true,
	"captureException": true,
}

// onlyLogs proves that the handler leaves the process as it found it. Any other call may hand the failure to
// something that restarts the process, such as a message to the parent.
func onlyLogs(body *ast.Node) bool {
	others := false
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) {
			callee := tsx.Unreparse(node.Expression())
			others = others || !ast.IsPropertyAccessExpression(callee) || !loggingMembers[callee.Name().Text()]
		}
		if !others {
			node.ForEachChild(visit)
		}
		return others
	}
	visit(body)
	return !others
}

type handlerVerdict struct {
	continues bool
	onlyLogs  bool
}

func CheckUncaughtException(context *rule.Context) {
	if !strings.Contains(context.Text, "uncaughtException") {
		return
	}
	file := rel.RelativeFile(context)
	if coreresource.IsIgnoredSource(context.FS(), context.File, file) {
		return
	}
	// One named handler can be registered many times.
	verdicts := map[*ast.Node]handlerVerdict{}
	relmisc.WalkNodes(context.File.AsNode(), func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) || !isProcessListenerCall(node, context.Checker) {
			return false
		}
		arguments := tsx.Arguments(node)
		if len(arguments) < 2 {
			return false
		}
		body := handlerBody(arguments[1], context.Checker)
		if body == nil {
			return false
		}
		verdict, judged := verdicts[body]
		if !judged {
			ends, known := endsOrRethrows(body, context)
			verdict.continues = known && !ends
			verdict.onlyLogs = verdict.continues && onlyLogs(body)
			verdicts[body] = verdict
		}
		if !verdict.continues {
			return false
		}
		line, character := tsx.ECMALineAndCharacter(context.File, context.Start(node))
		finding := rule.NewFinding(file, line+1, character+1, uncaughtExceptionRule,
			"This uncaughtException handler never exits or rethrows, so the process keeps running in an unknown state. Log the error, then shut down and exit with a non-zero code.")
		if verdict.onlyLogs {
			finding.Set("confidence", "confirmed")
			finding.Set("confidenceReason", evidence.LoggedCrash)
		} else if context.Scan.ProofOnly(uncaughtExceptionRule) {
			return false
		}
		context.Emit(finding)
		return false
	}, nil)
}
