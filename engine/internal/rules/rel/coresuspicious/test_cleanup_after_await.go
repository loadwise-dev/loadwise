package coresuspicious

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coreboundary"
	relcoreresource "github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coreresource"
	sharedcoreresource "github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// testCallbackNode is `TestCallback`, `(ArrowFunction | FunctionExpression) & { body: Block }`: a node of either kind.
type testCallbackNode = *ast.Node

// cleanupName is `Cleanup`.
type cleanupName string

const (
	cleanupKill          cleanupName = "kill"
	cleanupClose         cleanupName = "close"
	cleanupTerminate     cleanupName = "terminate"
	cleanupClearInterval cleanupName = "clearInterval"
)

// cleanupExecution is `CleanupExecution`.
type cleanupExecution struct {
	action      *ast.Node
	waitRegions []*ast.Node
	catchOnly   bool
	// Handed to code the rule does not know: enough to protect a later wait, not to report as the late cleanup.
	protectsOnly bool
}

// testBody is `TestBody`.
type testBody struct {
	callback testCallbackNode
	awaits   []*ast.Node
}

// scanContext is `ScanContext`; the checker is the context's.
type scanContext struct {
	bindings coreboundary.RequireBindings
	hasJest  func() bool
}

var (
	testNames    = map[string]bool{"it": true, "test": true, "specify": true, "fit": true}
	testModules  = map[string]bool{"test": true, "vitest": true, "@jest/globals": true, "mocha": true, "@playwright/test": true, "bun:test": true}
	hookNames    = map[string]bool{"after": true, "onTestFinished": true}
	contextHooks = map[string]bool{"after": true, "onTestFinished": true, "onTestFailed": true}
	eventMethods = map[string]bool{
		"on": true, "once": true, "addListener": true, "prependListener": true, "prependOnceListener": true,
		"addEventListener": true,
	}
	// A closure given to a timer runs on a schedule. `afterAll` registered inside a test is not that test's teardown.
	nonTeardownNames = map[string]bool{"setTimeout": true, "setInterval": true, "setImmediate": true, "afterAll": true}
	// Runners that do not run an `afterEach` registered inside a test as its teardown; Mocha does.
	noInTestAfterEachModules = map[string]bool{"test": true, "@jest/globals": true, "bun:test": true}
	childProcessMembers      = map[string]bool{"spawn": true, "fork": true, "exec": true, "execFile": true}
)

var awaitWord = jsre.MustCompile(`\bawait\b`, "")

// exportedIs is `binding?.exported === name`.
func exportedIs(binding *model.ModuleBinding, name string) bool {
	return binding != nil && binding.Exported != nil && *binding.Exported == name
}

// moduleIs is `binding?.module === name`.
func moduleIs(binding *model.ModuleBinding, name string) bool {
	return binding != nil && binding.Module == name
}

// moduleExport is `moduleExport(expression, checker, bindings)`.
func moduleExport(context *rule.Context, expression *ast.Node, bindings coreboundary.RequireBindings) *model.ModuleBinding {
	return coreboundary.ModuleExport(expression, context.Checker, bindings, nil)
}

// runnerName is "" where TypeScript returns undefined.
func runnerName(context *rule.Context, expression *ast.Node, bindings coreboundary.RequireBindings) string {
	if expression.Kind == ast.KindIdentifier && coresyntaxast.IsUnshadowedGlobal(expression, expression.Text(), context.Checker) {
		return expression.Text()
	}
	binding := moduleExport(context, expression, bindings)
	if binding != nil && binding.Module != "" && testModules[binding.Module] {
		if exportedIs(binding, "*") && expression.Kind == ast.KindIdentifier {
			return expression.Text()
		}
		if binding.Exported != nil {
			return *binding.Exported
		}
	}
	return ""
}

func isTestCallback(node *ast.Node) bool {
	return node != nil && (node.Kind == ast.KindArrowFunction || node.Kind == ast.KindFunctionExpression) &&
		node.Body().Kind == ast.KindBlock
}

// testCallback returns nil where TypeScript returns undefined.
func testCallback(context *rule.Context, call *ast.Node, bindings coreboundary.RequireBindings) testCallbackNode {
	// Most calls have no block callback. Resolve the runner only for compatible overloads.
	arguments := tsx.Arguments(call)
	callback := sharedmisc.UnwrapExpression(last(arguments))
	if !isTestCallback(callback) {
		// Jest's timeout and Vitest's legacy timeout/options overloads follow the callback.
		if len(arguments) != 3 {
			return nil
		}
		callback = sharedmisc.UnwrapExpression(arguments[1])
		if !isTestCallback(callback) {
			return nil
		}
	}
	callee := sharedmisc.UnwrapExpression(expressionOf(call))
	runner := callee
	if name, ok := coresyntaxast.StaticMemberName(callee); sharedcoreresource.IsAccess(callee) && ok && name == "only" {
		runner = sharedmisc.UnwrapExpression(expressionOf(callee))
	}
	name := runnerName(context, runner, bindings)
	if name == "" || !testNames[name] {
		return nil
	}
	return callback
}

// A test double written as an object literal listens to nothing, whatever its name.
func isObjectLiteralBinding(context *rule.Context, identifier *ast.Node) bool {
	symbol := context.Checker.GetSymbolAtLocation(identifier)
	if symbol == nil || symbol.ValueDeclaration == nil || symbol.ValueDeclaration.Kind != ast.KindVariableDeclaration {
		return false
	}
	initializer := sharedmisc.UnwrapExpression(tsx.Unreparse(symbol.ValueDeclaration.Initializer()))
	return initializer != nil && initializer.Kind == ast.KindObjectLiteralExpression
}

// cleanupMethod is "" where TypeScript returns undefined.
func cleanupMethod(context *rule.Context, declaration *ast.Node, bindings coreboundary.RequireBindings) cleanupName {
	initializer := sharedmisc.UnwrapExpression(tsx.Unreparse(declaration.Initializer()))
	if initializer == nil || declaration.Name().Kind != ast.KindIdentifier || relcoreresource.IsUsingDeclaration(declaration) {
		return ""
	}
	if initializer.Kind != ast.KindNewExpression && initializer.Kind != ast.KindCallExpression {
		return ""
	}
	callee := sharedmisc.UnwrapExpression(expressionOf(initializer))
	binding := moduleExport(context, callee, bindings)
	if initializer.Kind == ast.KindNewExpression {
		if (moduleIs(binding, "worker_threads") && exportedIs(binding, "Worker")) ||
			coresyntaxast.IsUnshadowedGlobal(callee, "Worker", context.Checker) {
			return cleanupTerminate
		}
		return ""
	}
	if moduleIs(binding, "child_process") && binding.Exported != nil && childProcessMembers[*binding.Exported] {
		return cleanupKill
	}
	if (moduleIs(binding, "fs") || moduleIs(binding, "chokidar")) && exportedIs(binding, "watch") {
		return cleanupClose
	}
	if relcoreresource.IsIntervalCall(initializer, context.Checker) {
		return cleanupClearInterval
	}
	if memberName, ok := coresyntaxast.StaticMemberName(callee); !sharedcoreresource.IsAccess(callee) || !ok || memberName != "listen" {
		return ""
	}
	receiver := sharedmisc.UnwrapExpression(expressionOf(callee))
	if receiver.Kind == ast.KindIdentifier && receiver.Text() == "app" && !isObjectLiteralBinding(context, receiver) {
		return cleanupClose
	}
	if receiver.Kind == ast.KindCallExpression {
		factory := moduleExport(context, expressionOf(receiver), bindings)
		if moduleIs(factory, "http") && exportedIs(factory, "createServer") {
			return cleanupClose
		}
	}
	return ""
}

// releaseCall returns nil where TypeScript returns undefined.
func releaseCall(context *rule.Context, reference *ast.Node, method cleanupName, bindings coreboundary.RequireBindings) *ast.Node {
	receiver := relcoreresource.OutermostWrapper(reference)
	access := tsx.Parent(receiver)
	if method == cleanupClearInterval {
		if access.Kind != ast.KindCallExpression || tsx.Unreparse(elementAt(tsx.Arguments(access), 0)) != receiver {
			return nil
		}
		callee := sharedmisc.UnwrapExpression(expressionOf(access))
		binding := moduleExport(context, callee, bindings)
		if coresyntaxast.IsUnshadowedGlobal(callee, string(method), context.Checker) ||
			(moduleIs(binding, "timers") && exportedIs(binding, string(method))) ||
			(callee.Kind == ast.KindPropertyAccessExpression &&
				callee.Name().Text() == string(method) &&
				(coresyntaxast.IsUnshadowedGlobal(expressionOf(callee), "globalThis", context.Checker) ||
					coresyntaxast.IsUnshadowedGlobal(expressionOf(callee), "window", context.Checker))) {
			return access
		}
		return nil
	}
	if !sharedcoreresource.IsAccess(access) || expressionOf(access) != receiver {
		return nil
	}
	if name, ok := coresyntaxast.StaticMemberName(access); !ok || name != string(method) {
		return nil
	}
	callee := relcoreresource.OutermostWrapper(access)
	call := tsx.Parent(callee)
	if call.Kind == ast.KindCallExpression && expressionOf(call) == callee {
		return call
	}
	return nil
}

// `async ({ onTestFinished }) => {}` takes the hook straight out of the test context.
func isDestructuredContextHook(context *rule.Context, callee *ast.Node, callback testCallbackNode) bool {
	if callee.Kind != ast.KindIdentifier {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(callee)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if declaration.Kind != ast.KindBindingElement || declaration.Parent.Parent != elementAt(tsx.Parameters(callback), 0) {
		return false
	}
	member := declaration.AsBindingElement().PropertyName
	if member == nil {
		member = declaration.Name()
	}
	return member.Kind == ast.KindIdentifier && contextHooks[member.Text()]
}

func isCleanupHook(context *rule.Context, call *ast.Node, callback testCallbackNode, bindings coreboundary.RequireBindings) bool {
	callee := sharedmisc.UnwrapExpression(expressionOf(call))
	if callee.Kind == ast.KindPropertyAccessExpression {
		receiver := sharedmisc.UnwrapExpression(expressionOf(callee))
		name := runnerName(context, receiver, bindings)
		contextParameter := elementAt(tsx.Parameters(callback), 0)
		if receiver.Kind == ast.KindIdentifier && contextParameter != nil {
			if symbol := context.Checker.GetSymbolAtLocation(receiver); symbol != nil && symbol.ValueDeclaration == contextParameter {
				return contextHooks[callee.Name().Text()]
			}
		}
		if name != "" && testNames[name] {
			return hookNames[callee.Name().Text()]
		}
	}
	if isDestructuredContextHook(context, callee, callback) {
		return true
	}
	name := runnerName(context, callee, bindings)
	return name != "" && hookNames[name]
}

func contains(ancestor *ast.Node, descendant *ast.Node) bool {
	return ancestor.Pos() <= descendant.Pos() && ancestor.End() >= descendant.End()
}

// The call or `using` declaration that takes a closure, possibly inside an object or array literal. Nil where
// TypeScript returns undefined.
func closureRegistration(closure *ast.Node) *ast.Node {
	value := relcoreresource.OutermostWrapper(closure)
	for {
		parent := tsx.Parent(value)
		if parent.Kind != ast.KindObjectLiteralExpression && parent.Kind != ast.KindArrayLiteralExpression && parent.Kind != ast.KindPropertyAssignment {
			break
		}
		value = relcoreresource.OutermostWrapper(parent)
	}
	owner := tsx.Parent(value)
	if owner.Kind == ast.KindCallExpression || owner.Kind == ast.KindNewExpression {
		for _, argument := range tsx.Arguments(owner) {
			if tsx.Unreparse(argument) == value {
				return owner
			}
		}
		return nil
	}
	if owner.Kind == ast.KindVariableDeclaration && relcoreresource.IsUsingDeclaration(owner) {
		return owner
	}
	return nil
}

func usesJest(context *rule.Context) bool {
	found := false
	walkNodes(context.File.AsNode(), func(node *ast.Node) bool {
		if node.Kind == ast.KindImportDeclaration && node.AsImportDeclaration().ModuleSpecifier.Kind == ast.KindStringLiteral && !found {
			found = node.AsImportDeclaration().ModuleSpecifier.Text() == "@jest/globals"
		}
		if node.Kind == ast.KindPropertyAccessExpression && !found {
			found = coresyntaxast.IsUnshadowedGlobal(expressionOf(node), "jest", context.Checker)
		}
		return found
	})
	return found
}

func isIgnoredAfterEach(context *rule.Context, call *ast.Node, bindings coreboundary.RequireBindings, hasJest func() bool) bool {
	callee := sharedmisc.UnwrapExpression(expressionOf(call))
	isAccessCallee := sharedcoreresource.IsAccess(callee)
	name := ""
	if isAccessCallee {
		name, _ = coresyntaxast.StaticMemberName(callee)
	} else {
		name = runnerName(context, callee, bindings)
	}
	if name != "afterEach" {
		return false
	}
	owner := callee
	if isAccessCallee {
		owner = sharedmisc.UnwrapExpression(expressionOf(callee))
	}
	if binding := moduleExport(context, owner, bindings); binding != nil && noInTestAfterEachModules[binding.Module] {
		return true
	}
	// A member named `afterEach` on anything but a runner is a local registrar, which `jest` says nothing about.
	if isAccessCallee && !testNames[runnerName(context, owner, bindings)] {
		return false
	}
	return hasJest()
}

func runsOutsideTeardown(context *rule.Context, registration *ast.Node, bindings coreboundary.RequireBindings, hasJest func() bool) bool {
	if registration.Kind != ast.KindCallExpression {
		return false
	}
	if isIgnoredAfterEach(context, registration, bindings, hasJest) {
		return true
	}
	callee := sharedmisc.UnwrapExpression(expressionOf(registration))
	if callee.Kind == ast.KindIdentifier {
		return nonTeardownNames[callee.Text()]
	}
	if !sharedcoreresource.IsAccess(callee) {
		return false
	}
	member, ok := coresyntaxast.StaticMemberName(callee)
	return ok && (eventMethods[member] || nonTeardownNames[member])
}

// releaseExecution returns nil where TypeScript returns undefined.
func releaseExecution(context *rule.Context, call *ast.Node, callback testCallbackNode, bindings coreboundary.RequireBindings, hasJest func() bool) *cleanupExecution {
	waitRegions := []*ast.Node{}
	catchOnly := false
	var closures []*ast.Node
	child := call
	for parent := tsx.Parent(child); parent != nil && parent != callback; child, parent = parent, tsx.Parent(parent) {
		if parent.Kind == ast.KindTryStatement && parent.AsTryStatement().CatchClause == child {
			catchOnly = true
			waitRegions = append(waitRegions, parent.AsTryStatement().TryBlock)
		}
		if parent.Kind == ast.KindTryStatement && parent.AsTryStatement().FinallyBlock == child {
			waitRegions = append(waitRegions, parent.AsTryStatement().TryBlock)
			if parent.AsTryStatement().CatchClause != nil {
				waitRegions = append(waitRegions, parent.AsTryStatement().CatchClause)
			}
		}
		if ast.IsFunctionLike(parent) {
			closures = append(closures, parent)
		}
	}
	if len(closures) == 0 {
		return &cleanupExecution{action: call, waitRegions: waitRegions, catchOnly: catchOnly}
	}
	registrations := make([]*ast.Node, 0, len(closures))
	for _, closure := range closures {
		registrations = append(registrations, closureRegistration(closure))
	}
	registration := last(registrations)
	if registration == nil {
		return nil
	}
	isHook := registration.Kind == ast.KindCallExpression && isCleanupHook(context, registration, callback, bindings)
	if !isHook {
		for _, candidate := range registrations {
			if candidate != nil && runsOutsideTeardown(context, candidate, bindings, hasJest) {
				return nil
			}
		}
	}
	return &cleanupExecution{action: registration, waitRegions: []*ast.Node{}, protectsOnly: !isHook}
}

func containsOwnStatement(body *ast.Node, matches func(node *ast.Node) bool) bool {
	found := false
	walkNodes(body, func(node *ast.Node) bool {
		if matches(node) && !sharedcoreresource.InsideNestedFunction(node, body) {
			found = true
		}
		return false
	})
	return found
}

func isSafeLiteralValue(expression *ast.Node) bool {
	inner := sharedmisc.UnwrapExpression(expression)
	if ast.IsLiteralExpression(inner) ||
		inner.Kind == ast.KindTrueKeyword ||
		inner.Kind == ast.KindFalseKeyword ||
		inner.Kind == ast.KindNullKeyword ||
		(inner.Kind == ast.KindIdentifier && inner.Text() == "undefined") {
		return true
	}
	if inner.Kind == ast.KindPrefixUnaryExpression &&
		(inner.AsPrefixUnaryExpression().Operator == ast.KindMinusToken || inner.AsPrefixUnaryExpression().Operator == ast.KindPlusToken) {
		return tsx.Unreparse(inner.AsPrefixUnaryExpression().Operand).Kind == ast.KindNumericLiteral
	}
	return false
}

func isSafeLiteralHandler(argument *ast.Node) bool {
	if argument == nil {
		return false
	}
	function := sharedmisc.UnwrapExpression(argument)
	if function == nil || (function.Kind != ast.KindArrowFunction && function.Kind != ast.KindFunctionExpression) {
		return false
	}
	// Plain identifier parameters bind without evaluating anything; initializers, destructuring and rest could throw.
	for _, parameter := range tsx.Parameters(function) {
		data := parameter.AsParameterDeclaration()
		if parameter.Name().Kind != ast.KindIdentifier || tsx.Unreparse(data.Initializer) != nil || data.DotDotDotToken != nil {
			return false
		}
	}
	if (function.Kind == ast.KindFunctionExpression && function.AsFunctionExpression().AsteriskToken != nil) || coresyntaxast.IsAsyncFunction(function) {
		return false
	}
	body := function.Body()
	if body.Kind != ast.KindBlock {
		return isSafeLiteralValue(body)
	}
	for _, statement := range tsx.Statements(body) {
		if statement.Kind == ast.KindEmptyStatement {
			continue
		}
		if statement.Kind == ast.KindReturnStatement {
			expression := tsx.Unreparse(statement.Expression())
			if expression == nil || isSafeLiteralValue(expression) {
				continue
			}
		}
		return false
	}
	return true
}

func isNativePromiseType(promiseType *checker.Type) bool {
	if promiseType.IsUnion() {
		members := promiseType.Types()
		if len(members) == 0 {
			return false
		}
		for _, member := range members {
			if !isNativePromiseType(member) {
				return false
			}
		}
		return true
	}
	symbol := promiseType.Symbol()
	if symbol == nil {
		symbol = promiseType.Alias().Symbol()
	}
	if symbol == nil || symbol.Name != "Promise" {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
			return true
		}
	}
	return false
}

func isSafeSettledArgument(context *rule.Context, argument *ast.Node) bool {
	unwrapped := sharedmisc.UnwrapExpression(argument)
	if unwrapped.Kind == ast.KindArrayLiteralExpression {
		for _, element := range unwrapped.AsArrayLiteralExpression().Elements.Nodes {
			if element.Kind == ast.KindSpreadElement {
				return false
			}
			item := sharedmisc.UnwrapExpression(element)
			if item.Kind != ast.KindIdentifier && !isSafeLiteralValue(item) {
				return false
			}
		}
		return true
	}
	if unwrapped.Kind != ast.KindIdentifier {
		return false
	}
	symbol := context.Checker.GetTypeAtLocation(unwrapped).Symbol()
	return symbol != nil && (symbol.Name == "Array" || symbol.Name == "ReadonlyArray")
}

// `await ready().catch(handler)`, `await Promise.allSettled([p1, p2])`, or a native `promise.then(ok, err)`
// with non-throwing literal-return handlers does not reject.
func catchesOwnRejection(context *rule.Context, awaited *ast.Node) bool {
	call := sharedmisc.UnwrapExpression(expressionOf(awaited))
	if call.Kind != ast.KindCallExpression {
		return false
	}
	callee := sharedmisc.UnwrapExpression(expressionOf(call))
	if !sharedcoreresource.IsAccess(callee) {
		return false
	}
	method, _ := coresyntaxast.StaticMemberName(callee)
	arguments := tsx.Arguments(call)
	if method == "allSettled" {
		return len(arguments) == 1 &&
			coresyntaxast.IsUnshadowedGlobal(expressionOf(callee), "Promise", context.Checker) &&
			isSafeSettledArgument(context, arguments[0])
	}
	if method == "then" {
		return len(arguments) >= 2 &&
			isNativePromiseType(context.Checker.GetTypeAtLocation(expressionOf(callee))) &&
			isSafeLiteralHandler(arguments[0]) &&
			isSafeLiteralHandler(arguments[1])
	}
	if method != "catch" {
		return false
	}
	handler := sharedmisc.UnwrapExpression(elementAt(arguments, 0))
	if handler == nil {
		return false
	}
	if handler.Kind != ast.KindArrowFunction && handler.Kind != ast.KindFunctionExpression {
		return true
	}
	return !containsOwnStatement(handler.Body(), func(node *ast.Node) bool { return node.Kind == ast.KindThrowStatement })
}

// A jump only skips the release if the loop, switch or label it leaves contains the release.
func skipsRelease(node *ast.Node, release *ast.Node) bool {
	if node.Kind == ast.KindReturnStatement || node.Kind == ast.KindThrowStatement {
		return true
	}
	if node.Kind != ast.KindBreakStatement && node.Kind != ast.KindContinueStatement {
		return false
	}
	label := node.Label()
	target := tsx.FindAncestor(tsx.Parent(node), func(parent *ast.Node) bool {
		if label != nil {
			return parent.Kind == ast.KindLabeledStatement && parent.Label().Text() == label.Text()
		}
		return ast.IsIterationStatement(parent, false) || (node.Kind == ast.KindBreakStatement && parent.Kind == ast.KindSwitchStatement)
	})
	return target != nil && contains(target, release)
}

// True when a rejection is handled and execution still reaches the release.
func rejectionReaches(context *rule.Context, awaited *ast.Node, release *ast.Node) bool {
	if catchesOwnRejection(context, awaited) {
		return true
	}
	child := awaited
	for parent := tsx.Parent(child); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if parent.Kind != ast.KindTryStatement || parent.AsTryStatement().TryBlock != child || parent.AsTryStatement().CatchClause == nil {
			continue
		}
		leaves := func(node *ast.Node) bool { return skipsRelease(node, release) }
		if context.Start(release) >= parent.End() && !containsOwnStatement(parent.AsTryStatement().CatchClause.AsCatchClause().Block, leaves) {
			return true
		}
	}
	return false
}

// cleanupAfterAwait returns nil where TypeScript returns undefined.
func cleanupAfterAwait(context *rule.Context, declaration *ast.Node, method cleanupName, body testBody, scan scanContext) *ast.Node {
	var waitsAfterCreation []*ast.Node
	for _, awaited := range body.awaits {
		if awaited.Pos() >= declaration.End() {
			waitsAfterCreation = append(waitsAfterCreation, awaited)
		}
	}
	if len(waitsAfterCreation) == 0 {
		return nil
	}
	methods := jskit.NewSet(string(method))
	noHandoffMethods := jskit.NewSet[string]()
	var releases []*cleanupExecution
	callbackBody := body.callback.Body()
	for _, reference := range relcoreresource.ReferencesTo(declaration, callbackBody, context.Checker) {
		call := releaseCall(context, reference, method, scan.bindings)
		if call == nil {
			if relcoreresource.ReferenceKind(reference, callbackBody, methods, noHandoffMethods) == relcoreresource.ReferenceKindHandoff {
				return nil
			}
			continue
		}
		if release := releaseExecution(context, call, body.callback, scan.bindings, scan.hasJest); release != nil {
			releases = append(releases, release)
		}
	}
	for _, awaited := range waitsAfterCreation {
		if cleanupProtects(releases, awaited) {
			continue
		}
		for _, release := range releases {
			if !release.protectsOnly && context.Start(release.action) >= awaited.End() && !rejectionReaches(context, awaited, release.action) {
				return release.action
			}
		}
	}
	return nil
}

// cleanupProtects reports whether some release still runs when the awaited operation fails.
func cleanupProtects(releases []*cleanupExecution, awaited *ast.Node) bool {
	for _, release := range releases {
		if !release.catchOnly && release.action.End() <= awaited.End() {
			return true
		}
		for _, region := range release.waitRegions {
			if contains(region, awaited) {
				return true
			}
		}
	}
	return false
}

// CheckTestCleanupAfterAwait is checkTestCleanupAfterAwait; sourceFile and the checker come from context.
func CheckTestCleanupAfterAwait(context *rule.Context, file string) []*rule.Finding {
	kind := sharedmisc.TestPathKindOf(file)
	if kind != sharedmisc.TestPathTestFile && kind != sharedmisc.TestPathTestDirectory && kind != sharedmisc.TestPathE2E {
		return []*rule.Finding{}
	}
	if sharedcoreresource.IsVendoredOrGenerated(context.File, file) {
		return []*rule.Finding{}
	}
	if !awaitWord.Test(context.Text) {
		return []*rule.Finding{}
	}
	findings := []*rule.Finding{}
	var callbacks []testCallbackNode
	seenCallbacks := map[*ast.Node]bool{}
	bindings := coreboundary.RequireBindings{}
	var cachedUsesJest *bool
	hasJest := func() bool {
		if cachedUsesJest == nil {
			computed := usesJest(context)
			cachedUsesJest = &computed
		}
		return *cachedUsesJest
	}
	// A describe callback holds tests but does not execute their bodies.
	walkNodes(context.File.AsNode(), func(container *ast.Node) bool {
		if container.Kind != ast.KindCallExpression {
			return false
		}
		if callback := testCallback(context, container, bindings); callback != nil && !seenCallbacks[callback] {
			seenCallbacks[callback] = true
			callbacks = append(callbacks, callback)
		}
		return false
	})
	for _, callback := range callbacks {
		var awaits []*ast.Node
		lastAwaitPosition := -1
		var declarations []*ast.Node
		callbackBody := callback.Body()
		coresyntaxast.ForEachExecutedNode(callbackBody, func(node *ast.Node) {
			if node.Kind != ast.KindAwaitExpression && node.Kind != ast.KindVariableDeclaration {
				return
			}
			if sharedcoreresource.InsideNestedFunction(node, callbackBody) {
				return
			}
			if node.Kind == ast.KindAwaitExpression {
				awaits = append(awaits, node)
				lastAwaitPosition = max(lastAwaitPosition, node.Pos())
			} else {
				declarations = append(declarations, node)
			}
		})
		for _, declaration := range declarations {
			if declaration.End() > lastAwaitPosition {
				continue
			}
			method := cleanupMethod(context, declaration, bindings)
			if method == "" {
				continue
			}
			cleanup := cleanupAfterAwait(context, declaration, method, testBody{callback: callback, awaits: awaits}, scanContext{bindings: bindings, hasJest: hasJest})
			if cleanup == nil {
				continue
			}
			findings = append(findings, sharedcoreresource.FindingAt(
				context.File,
				file,
				cleanup,
				"test-cleanup-after-await",
				"The test only cleans up `"+context.NodeText(declaration.Name())+"` after an await. A rejection can leave it running. Register cleanup before awaiting or use a finally block.",
			))
		}
	}
	return findings
}
