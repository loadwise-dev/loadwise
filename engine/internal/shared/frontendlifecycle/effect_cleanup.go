package frontendlifecycle

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// EffectCleanup is the TS interface EffectCleanup.
type EffectCleanup struct {
	Body          *ast.Node
	AlwaysReturns bool
	// Returns holds ReturnStatement nodes.
	Returns []*ast.Node
}

// argumentAt is `call.arguments[index]`: nil is the TS undefined.
func argumentAt(call *ast.Node, index int) *ast.Node {
	arguments := call.Arguments()
	if index >= len(arguments) {
		return nil
	}
	return arguments[index]
}

// hasAsteriskToken is `function.asteriskToken`: only function declarations, function expressions and methods
// can be generators; an arrow function has no such member.
func hasAsteriskToken(function *ast.Node) bool {
	switch function.Kind {
	case ast.KindFunctionDeclaration:
		return function.AsFunctionDeclaration().AsteriskToken != nil
	case ast.KindFunctionExpression:
		return function.AsFunctionExpression().AsteriskToken != nil
	case ast.KindMethodDeclaration:
		return function.AsMethodDeclaration().AsteriskToken != nil
	}
	return false
}

// A const object can still change. Only follow one when the listener calls are its only uses.
func ListenerOptions(argument *ast.Node, checkerAdapter *checker.Checker) *ast.Node {
	var value *ast.Node
	if argument != nil {
		value = callsyntax.SkipOuterExpressions(argument)
	}
	if value == nil || !ast.IsIdentifier(value) {
		return value
	}
	initializer := sharedmisc.ConstInitializer(value, checkerAdapter)
	if initializer == nil || ast.GetSourceFileOfNode(initializer) != ast.GetSourceFileOfNode(value) {
		return value
	}
	isolated := true
	for _, reference := range coresyntaxast.ReferencesOf(value, ast.GetSourceFileOfNode(value).AsNode(), checkerAdapter) {
		if isIsolatedReference(reference) {
			continue
		}
		isolated = false
		break
	}
	if isolated {
		return initializer
	}
	return value
}

// isIsolatedReference is the `every` callback of listenerOptions.
func isIsolatedReference(reference *ast.Node) bool {
	referenceParent := tsx.Parent(reference)
	if ast.IsVariableDeclaration(referenceParent) && referenceParent.Name() == reference {
		return true
	}
	options := sharedmisc.OutermostExpression(reference)
	call := tsx.Parent(options)
	if !ast.IsCallExpression(call) || argumentAt(call, 2) != options || !ast.IsPropertyAccessExpression(call.Expression()) {
		return false
	}
	method := call.Expression().Name().Text()
	return method == "addEventListener" || method == "removeEventListener"
}

// Unknown options can run getters or change between registration and removal. known == false is the TS undefined.
func ListenerCapture(options *ast.Node) (capture bool, known bool) {
	var value *ast.Node
	if options != nil {
		value = callsyntax.SkipOuterExpressions(options)
	}
	if value == nil || value.Kind == ast.KindFalseKeyword {
		return false, true
	}
	if value.Kind == ast.KindTrueKeyword {
		return true, true
	}
	if !ast.IsObjectLiteralExpression(value) {
		return false, false
	}
	capture = false
	for _, property := range value.Properties() {
		if ast.IsShorthandPropertyAssignment(property) && property.Name().Text() != "capture" {
			continue
		}
		if !ast.IsPropertyAssignment(property) || ast.IsComputedPropertyName(property.Name()) {
			return false, false
		}
		if property.Name().Text() != "capture" {
			continue
		}
		flag := callsyntax.SkipOuterExpressions(property.Initializer())
		if flag.Kind == ast.KindTrueKeyword {
			capture = true
		} else if flag.Kind == ast.KindFalseKeyword {
			capture = false
		} else {
			return false, false
		}
	}
	return capture, true
}

// A lifecycle method receives the component as this. An arrow assigned directly
// to the hook property captures its surrounding scope, unlike an arrow inside the method.
func arrowOptionOwner(node *ast.Node) *ast.Node {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if !ast.IsFunctionLike(current) {
			continue
		}
		if !ast.IsArrowFunction(current) {
			return nil
		}
		owner := tsx.Parent(sharedmisc.OutermostExpression(current))
		if ast.IsPropertyAssignment(owner) {
			return tsx.Parent(owner)
		}
	}
	return nil
}

// SameValue ports sameValue; a nil expression is the TS undefined.
func SameValue(leftExpression *ast.Node, rightExpression *ast.Node, checkerAdapter *checker.Checker) bool {
	if leftExpression == nil || rightExpression == nil {
		return false
	}
	left := callsyntax.SkipOuterExpressions(leftExpression)
	right := callsyntax.SkipOuterExpressions(rightExpression)
	if left.Kind == ast.KindThisKeyword {
		return right.Kind == ast.KindThisKeyword && arrowOptionOwner(left) == arrowOptionOwner(right)
	}
	if ast.IsStringLiteralLike(left) && ast.IsStringLiteralLike(right) {
		return left.Text() == right.Text()
	}
	if ast.IsIdentifier(left) && ast.IsIdentifier(right) {
		symbol := checkerAdapter.GetSymbolAtLocation(left)
		return symbol != nil && symbol == checkerAdapter.GetSymbolAtLocation(right)
	}
	leftMember, leftIsMember := coresyntaxast.MemberAccess(left)
	rightMember, rightIsMember := coresyntaxast.MemberAccess(right)
	if leftIsMember && rightIsMember {
		return leftMember.Name == rightMember.Name && SameValue(leftMember.Receiver, rightMember.Receiver, checkerAdapter)
	}
	return ast.IsElementAccessExpression(left) &&
		ast.IsElementAccessExpression(right) &&
		SameValue(left.Expression(), right.Expression(), checkerAdapter) &&
		SameValue(left.AsElementAccessExpression().ArgumentExpression, right.AsElementAccessExpression().ArgumentExpression, checkerAdapter)
}

// Follow named aliases only. Two separate function literals or bind calls create distinct callbacks.
func AliasTarget(expression *ast.Node, checkerAdapter *checker.Checker) *ast.Node {
	if expression == nil {
		return nil
	}
	current := callsyntax.SkipOuterExpressions(expression)
	if !ast.IsIdentifier(current) {
		return current
	}
	targets := aliasTargetsKey.InChecker(checkerAdapter, func() map[*ast.Node]*ast.Node { return map[*ast.Node]*ast.Node{} })
	target := targets[current]
	if target == nil {
		target = readAliasTarget(current, checkerAdapter)
		targets[current] = target
	}
	return target
}

var aliasTargetsKey = rule.NewKey[map[*ast.Node]*ast.Node]("frontendlifecycle.alias-targets")

func readAliasTarget(current *ast.Node, checkerAdapter *checker.Checker) *ast.Node {
	seen := map[*ast.Node]bool{}
	for ast.IsIdentifier(current) && !seen[current] {
		seen[current] = true
		value := sharedmisc.ConstInitializer(current, checkerAdapter)
		if value == nil || !ast.IsIdentifier(value) {
			break
		}
		current = value
	}
	return current
}

func separateCases(read *ast.Node, clause *ast.Node) bool {
	clauses := clause.Parent.AsCaseBlock().Clauses.Nodes
	var other *ast.Node
	for _, candidate := range clauses {
		if candidate.Pos() <= read.Pos() && read.End() <= candidate.End() {
			other = candidate
			break
		}
	}
	if other == nil || other == clause {
		return false
	}
	earlier := clause
	if other.Pos() < clause.Pos() {
		earlier = other
	}
	for _, statement := range earlier.Statements() {
		if ast.IsBreakStatement(statement) || ast.IsThrowStatement(statement) || ast.IsReturnStatement(statement) {
			return true
		}
	}
	return false
}

func inOppositeBranch(read *ast.Node, write *ast.Node) bool {
	for branch := write; branch.Parent != nil && !ast.IsFunctionLike(branch.Parent); branch = branch.Parent {
		parent := branch.Parent
		if (parent.Kind == ast.KindCaseClause || parent.Kind == ast.KindDefaultClause) && separateCases(read, parent) {
			return true
		}
		if !ast.IsIfStatement(parent) || parent.AsIfStatement().ElseStatement == nil {
			continue
		}
		var other *ast.Node
		if branch == parent.AsIfStatement().ThenStatement {
			other = parent.AsIfStatement().ElseStatement
		} else if branch == parent.AsIfStatement().ElseStatement {
			other = parent.AsIfStatement().ThenStatement
		}
		if other != nil && read.Pos() >= other.Pos() && read.End() <= other.End() {
			return true
		}
	}
	return false
}

// Aliases read the original binding at their initializer. A later reassignment does
// not invalidate two snapshots that both precede it.
func SameSnapshot(left *ast.Node, right *ast.Node, checkerAdapter *checker.Checker) bool {
	first := AliasTarget(left, checkerAdapter)
	second := AliasTarget(right, checkerAdapter)
	if first == nil || second == nil || !SameValue(first, second, checkerAdapter) {
		return false
	}
	if !ast.IsIdentifier(first) || !ast.IsIdentifier(second) || first == second {
		return true
	}
	start := min(first.Pos(), second.Pos())
	end := max(first.Pos(), second.Pos())
	references, found := sharedmisc.ScopeIdentifiers(checkerAdapter, ast.GetSourceFileOfNode(first).AsNode()).Get(first.Text())
	if !found {
		return true
	}
	for _, reference := range references {
		if reference.Pos() > start &&
			// A saved alias in this callback predates the write itself. Separate hooks can be declared in either order.
			(reference.Pos() < end || (reference == first && coresyntaxast.EnclosingFunction(first) == coresyntaxast.EnclosingFunction(second))) &&
			ast.IsAssignmentTarget(reference) &&
			sharedmisc.SymbolOf(reference, checkerAdapter) == sharedmisc.SymbolOf(first, checkerAdapter) &&
			!inOppositeBranch(first, reference) {
			return false
		}
	}
	return true
}

// Where an acquisition keeps its handle: `const timer = ...`, `timer = ...` or `ref.current = ...`, through casts.
func HandleTarget(acquisition *ast.Node) *ast.Node {
	owner := tsx.Parent(sharedmisc.OutermostExpression(acquisition))
	if ast.IsVariableDeclaration(owner) && ast.IsIdentifier(owner.Name()) {
		return owner.Name()
	}
	if ast.IsBinaryExpression(owner) && owner.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		return callsyntax.SkipOuterExpressions(owner.AsBinaryExpression().Left)
	}
	return nil
}

func flagSymbol(flag *ast.Node, checkerAdapter *checker.Checker) *ast.Symbol {
	if ast.IsShorthandPropertyAssignment(tsx.Parent(flag)) {
		return checkerAdapter.GetShorthandAssignmentValueSymbol(tsx.Parent(flag))
	}
	return checkerAdapter.GetSymbolAtLocation(flag)
}

// captureFlagOf is the callback of the `map` in sameCaptureVariable: the identifier a `capture` property holds.
func captureFlagOf(options *ast.Node) *ast.Node {
	if options == nil {
		return nil
	}
	value := callsyntax.SkipOuterExpressions(options)
	if !ast.IsObjectLiteralExpression(value) {
		return nil
	}
	for _, property := range value.Properties() {
		if ast.IsSpreadAssignment(property) || ast.IsMethodDeclaration(property) {
			return nil
		}
	}
	var property *ast.Node
	for _, candidate := range value.Properties() {
		if (ast.IsShorthandPropertyAssignment(candidate) && candidate.Name().Text() == "capture") ||
			(ast.IsPropertyAssignment(candidate) &&
				!ast.IsComputedPropertyName(candidate.Name()) &&
				candidate.Name().Text() == "capture") {
			property = candidate
			break
		}
	}
	if property == nil {
		return nil
	}
	var flag *ast.Node
	if ast.IsShorthandPropertyAssignment(property) {
		flag = property.Name()
	} else if ast.IsPropertyAssignment(property) &&
		!ast.IsComputedPropertyName(property.Name()) &&
		property.Name().Text() == "capture" {
		flag = callsyntax.SkipOuterExpressions(property.Initializer())
	}
	if flag != nil && ast.IsIdentifier(flag) {
		return flag
	}
	return nil
}

// `{ capture }` on both calls: the flag is unknown, but it is the same unchanged variable on both sides.
func sameCaptureVariable(acquisitionOptions *ast.Node, releaseOptions *ast.Node, checkerAdapter *checker.Checker) bool {
	first := captureFlagOf(acquisitionOptions)
	second := captureFlagOf(releaseOptions)
	if first == nil || second == nil {
		return false
	}
	symbol := flagSymbol(first, checkerAdapter)
	if symbol == nil || symbol != flagSymbol(second, checkerAdapter) {
		return false
	}
	for _, reference := range coresyntaxast.ReferencesOf(first, ast.GetSourceFileOfNode(first).AsNode(), checkerAdapter) {
		if ast.IsAssignmentTarget(reference) {
			return false
		}
	}
	return true
}

// A signal only releases the listener when cleanup aborts the controller
// that supplied it. An unrelated abort or a signal by itself is insufficient.
func abortsListener(acquisition, receiver *ast.Node, typeChecker *checker.Checker) bool {
	controller := AliasTarget(receiver, typeChecker)
	if !ast.IsIdentifier(controller) {
		return false
	}
	initializer := sharedmisc.ConstInitializer(controller, typeChecker)
	if initializer == nil || !ast.IsNewExpression(initializer) {
		return false
	}
	constructor := initializer.Expression()
	if !ast.IsIdentifier(constructor) || constructor.Text() != "AbortController" || !collections.IsBrowserGlobal(constructor, typeChecker) {
		return false
	}
	options := ListenerOptions(argumentAt(acquisition, 2), typeChecker)
	signal := collections.ReadProperty(options, "signal")
	if signal == nil {
		return false
	}
	signal = callsyntax.SkipOuterExpressions(signal)
	if ast.IsIdentifier(signal) {
		signal = sharedmisc.ConstInitializer(signal, typeChecker)
	}
	return signal != nil && ast.IsPropertyAccessExpression(signal) && signal.Name().Text() == "signal" &&
		SameValue(controller, AliasTarget(signal.Expression(), typeChecker), typeChecker)
}

// SameListenerCapture checks the one DOM listener option that affects removal.
func SameListenerCapture(acquisition, release *ast.Node, checkerAdapter *checker.Checker) bool {
	acquisitionOptions := ListenerOptions(argumentAt(acquisition, 2), checkerAdapter)
	releaseOptions := ListenerOptions(argumentAt(release, 2), checkerAdapter)
	capture, captureKnown := ListenerCapture(acquisitionOptions)
	if !captureKnown {
		return sameCaptureVariable(acquisitionOptions, releaseOptions, checkerAdapter)
	}
	releaseCapture, releaseKnown := ListenerCapture(releaseOptions)
	return releaseKnown && capture == releaseCapture
}

// Releases ports releases; release is the TS Expression.
func Releases(acquisition *ast.Node, method string, release *ast.Node, checkerAdapter *checker.Checker) bool {
	if !ast.IsCallExpression(release) {
		return false
	}
	if method == "removeEventListener" {
		if !ast.IsCallExpression(acquisition) ||
			!ast.IsPropertyAccessExpression(acquisition.Expression()) ||
			!ast.IsPropertyAccessExpression(release.Expression()) {
			return false
		}
		if release.Expression().Name().Text() == "abort" {
			return abortsListener(acquisition, release.Expression().Expression(), checkerAdapter)
		}
		if release.Expression().Name().Text() != method {
			return false
		}
		return SameListenerCapture(acquisition, release, checkerAdapter) &&
			SameValue(acquisition.Expression().Expression(), release.Expression().Expression(), checkerAdapter) &&
			SameValue(argumentAt(acquisition, 0), argumentAt(release, 0), checkerAdapter) &&
			SameSnapshot(argumentAt(acquisition, 1), argumentAt(release, 1), checkerAdapter)
	}
	handle := HandleTarget(acquisition)
	if handle == nil {
		return false
	}
	if method == "clearInterval" {
		return ((ast.IsIdentifier(release.Expression()) && release.Expression().Text() == method) ||
			(ast.IsPropertyAccessExpression(release.Expression()) && release.Expression().Name().Text() == method)) &&
			IsTimerGlobal(release.Expression(), checkerAdapter) &&
			SameValue(handle, argumentAt(release, 0), checkerAdapter)
	}
	return ast.IsPropertyAccessExpression(release.Expression()) &&
		release.Expression().Name().Text() == method &&
		SameValue(handle, release.Expression().Expression(), checkerAdapter)
}

func mayExit(node *ast.Node) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	return ast.IsReturnStatement(node) ||
		ast.IsThrowStatement(node) ||
		tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return mayExit(child) })
}

func alwaysReturns(node *ast.Node) bool {
	if ast.IsReturnStatement(node) {
		return true
	}
	if ast.IsIfStatement(node) {
		ifStatement := node.AsIfStatement()
		return ifStatement.ElseStatement != nil && alwaysReturns(ifStatement.ThenStatement) && alwaysReturns(ifStatement.ElseStatement)
	}
	if !ast.IsBlock(node) {
		return false
	}
	for _, statement := range node.Statements() {
		if alwaysReturns(statement) {
			return true
		}
	}
	return false
}

// handleGuard is the TS type HandleGuard; the empty value is the TS undefined.
type handleGuard string

const (
	handleGuardPresent handleGuard = "present"
	handleGuardAbsent  handleGuard = "absent"
)

// Work backwards so both arms of an if share the same continuation without enumerating paths.
func disposesOnEveryPath(
	statement *ast.Node,
	continuation bool,
	matches func(expression *ast.Node) bool,
	guardOf func(condition *ast.Node) handleGuard,
) bool {
	if ast.IsBlock(statement) {
		statements := statement.Statements()
		next := continuation
		for index := len(statements) - 1; index >= 0; index-- {
			next = disposesOnEveryPath(statements[index], next, matches, guardOf)
		}
		return next
	}
	if ast.IsIfStatement(statement) {
		ifStatement := statement.AsIfStatement()
		thenDisposes := disposesOnEveryPath(ifStatement.ThenStatement, continuation, matches, guardOf)
		// `if (timer) clearInterval(timer)` and `if (!timer) return`: a handle that was never assigned has
		// nothing to release.
		var guard handleGuard
		if ifStatement.ElseStatement == nil {
			guard = guardOf(ifStatement.Expression)
		}
		if guard == handleGuardAbsent {
			return continuation
		}
		if guard == handleGuardPresent {
			return thenDisposes || continuation
		}
		if !thenDisposes {
			return false
		}
		if ifStatement.ElseStatement != nil {
			return disposesOnEveryPath(ifStatement.ElseStatement, continuation, matches, guardOf)
		}
		return continuation
	}
	if ast.IsReturnStatement(statement) {
		return statement.Expression() != nil && matches(statement.Expression())
	}
	if ast.IsExpressionStatement(statement) {
		return continuation || matches(statement.Expression())
	}
	return continuation && !mayExit(statement)
}

func returnedDisposes(
	expression *ast.Node,
	matches func(release *ast.Node) bool,
	guardOf func(condition *ast.Node) handleGuard,
) bool {
	if expression == nil {
		return false
	}
	disposer := callsyntax.SkipOuterExpressions(expression)
	if ast.IsConditionalExpression(disposer) {
		conditional := disposer.AsConditionalExpression()
		return returnedDisposes(conditional.WhenTrue, matches, guardOf) &&
			returnedDisposes(conditional.WhenFalse, matches, guardOf)
	}
	if !ast.IsArrowFunction(disposer) && !ast.IsFunctionExpression(disposer) {
		// A helper can own the resource even if its implementation is outside this callback.
		return (ast.IsIdentifier(disposer) && disposer.Text() != "undefined") ||
			ast.IsCallExpression(disposer) ||
			ast.IsPropertyAccessExpression(disposer)
	}
	if hasAsteriskToken(disposer) {
		return false
	}
	if ast.IsBlock(disposer.Body()) {
		return disposesOnEveryPath(disposer.Body(), false, matches, guardOf)
	}
	return matches(disposer.Body())
}

// `handle` or `handle !== undefined` hold something to release; `!handle` or `handle === null` do not.
func handleGuardOf(condition *ast.Node, handle *ast.Node, checkerAdapter *checker.Checker) handleGuard {
	test := callsyntax.SkipOuterExpressions(condition)
	if ast.IsPrefixUnaryExpression(test) && test.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		inner := handleGuardOf(test.AsPrefixUnaryExpression().Operand, handle, checkerAdapter)
		if inner == "" {
			return ""
		}
		if inner == handleGuardPresent {
			return handleGuardAbsent
		}
		return handleGuardPresent
	}
	if !ast.IsBinaryExpression(test) {
		if SameValue(test, handle, checkerAdapter) {
			return handleGuardPresent
		}
		return ""
	}
	binary := test.AsBinaryExpression()
	kind := binary.OperatorToken.Kind
	isNotEqual := kind == ast.KindExclamationEqualsToken || kind == ast.KindExclamationEqualsEqualsToken
	isEqual := kind == ast.KindEqualsEqualsToken || kind == ast.KindEqualsEqualsEqualsToken
	other := callsyntax.SkipOuterExpressions(binary.Right)
	isAbsentValue := other.Kind == ast.KindNullKeyword || (ast.IsIdentifier(other) && other.Text() == "undefined")
	if !(isNotEqual || isEqual) || !isAbsentValue || !SameValue(binary.Left, handle, checkerAdapter) {
		return ""
	}
	if isNotEqual {
		return handleGuardPresent
	}
	return handleGuardAbsent
}

// `window.addEventListener(...)` as a statement or `const timer = setInterval(...)`.
func acquiringStatement(site *ast.Node) *ast.Node {
	holder := tsx.Parent(sharedmisc.OutermostExpression(site))
	var statement *ast.Node
	if ast.IsVariableDeclaration(holder) && ast.IsVariableDeclarationList(tsx.Parent(holder)) {
		statement = tsx.Parent(tsx.Parent(holder))
	} else if ast.IsBinaryExpression(holder) {
		statement = tsx.Parent(holder)
	} else {
		statement = holder
	}
	if ast.IsExpressionStatement(statement) || ast.IsVariableStatement(statement) {
		return statement
	}
	return nil
}

// Only a registration with the same capture flag is released by the same `removeEventListener` call.
func isSiblingRegistration(statement *ast.Node, site *ast.Node, checkerAdapter *checker.Checker) bool {
	if !ast.IsExpressionStatement(statement) || !ast.IsCallExpression(statement.Expression()) {
		return false
	}
	callee := statement.Expression().Expression()
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "addEventListener" {
		return false
	}
	if !ast.IsCallExpression(site) {
		return false
	}
	capture, known := ListenerCapture(ListenerOptions(argumentAt(site, 2), checkerAdapter))
	if !known {
		return false
	}
	siblingCapture, siblingKnown := ListenerCapture(ListenerOptions(argumentAt(statement.Expression(), 2), checkerAdapter))
	return siblingKnown && capture == siblingCapture
}

// A top-level effect branch can fall through when it did not acquire the resource.
func directBranchDisposer(body *ast.Node, site *ast.Node, checkerAdapter *checker.Checker) *ast.Node {
	acquisition := acquiringStatement(site)
	if acquisition == nil {
		return nil
	}
	branch := tsx.Parent(acquisition)
	if !ast.IsBlock(branch) || !ast.IsIfStatement(tsx.Parent(branch)) || tsx.Parent(tsx.Parent(branch)) != body {
		return nil
	}
	statements := branch.Statements()
	acquisitionIndex := -1
	for index, statement := range statements {
		if statement == acquisition {
			acquisitionIndex = index
			break
		}
	}
	following := statements[acquisitionIndex+1:]
	// An intervening operation can fail before React receives the cleanup. Registering another listener on
	// the same branch is the exception: both registrations belong to the one cleanup.
	var next *ast.Node
	for _, statement := range following {
		if !ast.IsEmptyStatement(statement) && !isSiblingRegistration(statement, site, checkerAdapter) {
			next = statement
			break
		}
	}
	if next == nil || !ast.IsReturnStatement(next) || next.Expression() == nil {
		return nil
	}
	disposer := callsyntax.SkipOuterExpressions(next.Expression())
	if ast.IsArrowFunction(disposer) || ast.IsFunctionExpression(disposer) {
		return disposer
	}
	return nil
}

// EffectCleanupEffectCleanup is the function effectCleanup (the interface keeps the name EffectCleanup).
func EffectCleanupEffectCleanup(body *ast.Node) *EffectCleanup {
	cleanup := &EffectCleanup{Body: body, AlwaysReturns: alwaysReturns(body), Returns: []*ast.Node{}}
	if cleanup.AlwaysReturns {
		collections.WalkSkippingFunctions(body, func(node *ast.Node) {
			if ast.IsReturnStatement(node) {
				cleanup.Returns = append(cleanup.Returns, node)
			}
		})
	}
	return cleanup
}

// EffectDisposes ports effectDisposes.
func EffectDisposes(cleanup *EffectCleanup, site *ast.Node, checkerAdapter *checker.Checker, matches func(expression *ast.Node) bool) bool {
	callback := tsx.Parent(cleanup.Body)
	if ast.IsFunctionLike(callback) && ast.GetCombinedModifierFlags(callback)&ast.ModifierFlagsAsync != 0 {
		return false
	}
	var branchDisposer *ast.Node
	if !cleanup.AlwaysReturns {
		branchDisposer = directBranchDisposer(cleanup.Body, site, checkerAdapter)
	}
	if !cleanup.AlwaysReturns && branchDisposer == nil {
		return false
	}
	activeHelpers := map[*ast.Node]bool{}
	handle := HandleTarget(site)
	guardOf := func(condition *ast.Node) handleGuard {
		if handle == nil {
			return ""
		}
		return handleGuardOf(condition, handle, checkerAdapter)
	}
	var matchesCleanup func(expression *ast.Node) bool
	matchesCleanup = func(expression *ast.Node) bool {
		if matches(expression) {
			return true
		}
		if !ast.IsCallExpression(expression) || len(expression.Arguments()) > 0 || !ast.IsIdentifier(expression.Expression()) {
			return false
		}
		symbol := checkerAdapter.GetSymbolAtLocation(expression.Expression())
		if symbol == nil {
			return false
		}
		declaration := symbol.ValueDeclaration
		if declaration == nil || ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(site) {
			return false
		}
		helper := declaration
		if ast.IsVariableDeclaration(declaration) && tsx.Parent(declaration).Flags&ast.NodeFlagsConst != 0 && declaration.Initializer() != nil {
			helper = callsyntax.SkipOuterExpressions(declaration.Initializer())
		}
		if (!ast.IsArrowFunction(helper) && !ast.IsFunctionExpression(helper) && !ast.IsFunctionDeclaration(helper)) ||
			helper.Body() == nil ||
			hasAsteriskToken(helper) ||
			len(tsx.Parameters(helper)) > 0 ||
			activeHelpers[helper] {
			return false
		}
		activeHelpers[helper] = true
		var result bool
		if ast.IsBlock(helper.Body()) {
			result = disposesOnEveryPath(helper.Body(), false, matchesCleanup, guardOf)
		} else {
			result = matchesCleanup(helper.Body())
		}
		delete(activeHelpers, helper)
		return result
	}
	if branchDisposer != nil {
		return returnedDisposes(branchDisposer, matchesCleanup, guardOf)
	}
	exitCount := 0
	for _, exit := range cleanup.Returns {
		if exit.End() <= site.End() {
			continue
		}
		exitCount++
		if !returnedDisposes(exit.Expression(), matchesCleanup, guardOf) {
			return false
		}
	}
	return exitCount > 0
}
