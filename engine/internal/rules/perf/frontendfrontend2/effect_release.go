package frontendfrontend2

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var timerReleases = jskit.NewSet("clearInterval", "clearTimeout")

// returnedCleanup says what the cleanup that an effect returns does with a resource.
type returnedCleanup int

const (
	leavesResource returnedCleanup = iota
	// unseenCleanup is a helper whose code is elsewhere, so it may release the resource.
	unseenCleanup
	releasesResource
)

const unseenCleanupReason = "The effect returns a cleanup whose code this check could not follow, so it may release the resource."

// effectRelease looks for the release of one resource in the cleanup that the effect returns after starting it.
type effectRelease struct {
	body        *ast.Node
	site        *ast.Node
	began       *ast.Node
	method      string
	handle      *ast.Node
	start       startFacts
	lists       []*ast.Node
	typeChecker *checker.Checker
}

func newEffectRelease(body, site *ast.Node, leak *frontendlifecycle.Leak, typeChecker *checker.Checker) effectRelease {
	release := effectRelease{body: body, site: site, method: leak.Release, handle: keptHandle(site), typeChecker: typeChecker}
	release.began = site
	// An observer holds nothing until it is told what to observe.
	if observation := release.onlyObservation(); observation != nil {
		release.began = observation
	}
	release.start = factsAtStart(release.began, body, release.namesResource, typeChecker)
	return release
}

// byReturnedCleanup is what the effect's cleanup does with the resource, in the worst way the effect can end.
func (release effectRelease) byReturnedCleanup() returnedCleanup {
	// React gets a promise from an async effect, and never runs what that resolves to.
	if ast.GetCombinedModifierFlags(tsx.Parent(release.body))&ast.ModifierFlagsAsync != 0 || release.finallyReturns() {
		return leavesResource
	}
	returns, always := release.returnsAfterStart()
	if !always || len(returns) == 0 {
		return leavesResource
	}
	release.lists = release.listsWithResource()
	worst := releasesResource
	for _, returned := range returns {
		worst = min(worst, release.inCleanup(returned.Expression()))
	}
	return worst
}

// finallyReturns: a `return` in a `finally` replaces the cleanup that the `try` around the resource returns.
func (release effectRelease) finallyReturns() bool {
	for child := release.began; child != release.body; child = tsx.Parent(child) {
		around := tsx.Parent(child)
		if !ast.IsTryStatement(around) {
			continue
		}
		finalizer := around.AsTryStatement().FinallyBlock
		if finalizer == nil || finalizer == child {
			continue
		}
		returns := false
		collections.WalkSkippingFunctions(finalizer, func(node *ast.Node) { returns = returns || ast.IsReturnStatement(node) })
		if returns {
			return true
		}
	}
	return false
}

// cleansUpSomethingElse: the effect returns a cleanup, so its author expects it to end, but this resource is left out.
func (release effectRelease) cleansUpSomethingElse() bool {
	returns, _ := release.returnsAfterStart()
	return slices.ContainsFunc(returns, func(returned *ast.Node) bool {
		cleanup := skipOuterExpressions(returned.Expression())
		return cleanup != nil && (ast.IsArrowFunction(cleanup) || ast.IsFunctionExpression(cleanup))
	})
}

// keptHandle also reads `const timer = visible ? setInterval(...) : undefined` and `visible && setInterval(...)`.
func keptHandle(site *ast.Node) *ast.Node {
	acquisition := site
	for {
		holder := tsx.Parent(sharedmisc.OutermostExpression(acquisition))
		isChoice := ast.IsConditionalExpression(holder) ||
			ast.IsBinaryExpression(holder) && ast.IsLogicalOrCoalescingBinaryOperator(holder.AsBinaryExpression().OperatorToken.Kind)
		if !isChoice {
			return frontendlifecycle.HandleTarget(acquisition)
		}
		acquisition = holder
	}
}

// namesResource: the expression is the kept handle, or the function that listens.
func (release effectRelease) namesResource(expression *ast.Node) bool {
	resource := release.handle
	if release.method == "removeEventListener" {
		resource = astkit.RawArgument(release.site, 1)
	}
	return resource != nil && frontendlifecycle.SameValue(expression, resource, release.typeChecker)
}

// returnsAfterStart lists the returns that can end the effect once it has started the resource. always is false when the
// effect can also end without one, which leaves React no cleanup to run.
func (release effectRelease) returnsAfterStart() (returns []*ast.Node, always bool) {
	for child := release.began; child != release.body; child = tsx.Parent(child) {
		block := tsx.Parent(child)
		if !ast.IsBlock(block) {
			continue
		}
		statements := tsx.Statements(block)
		for _, statement := range statements[slices.Index(statements, child)+1:] {
			collections.WalkSkippingFunctions(statement, func(node *ast.Node) {
				if ast.IsReturnStatement(node) {
					returns = append(returns, node)
				}
			})
			if release.alwaysEnds(statement) {
				return returns, true
			}
		}
	}
	return returns, false
}

func (release effectRelease) alwaysEnds(statement *ast.Node) bool {
	switch {
	case ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement):
		return true
	case ast.IsBlock(statement):
		return slices.ContainsFunc(tsx.Statements(statement), release.alwaysEnds)
	case ast.IsIfStatement(statement):
		choice := statement.AsIfStatement()
		endsOtherwise := choice.ElseStatement != nil && release.alwaysEnds(choice.ElseStatement)
		return release.start.onEveryBranch(choice.Expression, release.alwaysEnds(choice.ThenStatement), endsOtherwise)
	}
	return false
}

func (release effectRelease) inCleanup(returned *ast.Node) returnedCleanup {
	cleanup := skipOuterExpressions(returned)
	if cleanup == nil {
		return leavesResource
	}
	if ast.IsIdentifier(cleanup) {
		if initializer := sharedmisc.ConstInitializer(cleanup, release.typeChecker); initializer != nil {
			cleanup = initializer
		}
	}
	if !ast.IsArrowFunction(cleanup) && !ast.IsFunctionExpression(cleanup) {
		if ast.IsCallExpression(cleanup) || ast.IsPropertyAccessExpression(cleanup) ||
			ast.IsIdentifier(cleanup) && cleanup.Text() != "undefined" {
			return unseenCleanup
		}
		return leavesResource
	}
	// Calling a generator runs none of its code.
	if ast.IsFunctionExpression(cleanup) && cleanup.AsFunctionExpression().AsteriskToken != nil || !release.byFunction(cleanup) {
		return leavesResource
	}
	return releasesResource
}

func (release effectRelease) byFunction(function *ast.Node) bool {
	if ast.IsBlock(function.Body()) {
		return release.byStatement(function.Body(), false)
	}
	return release.byExpression(function.Body())
}

// byStatement: every path from the statement on releases the resource. later says whether what follows it does.
func (release effectRelease) byStatement(statement *ast.Node, later bool) bool {
	switch {
	case ast.IsBlock(statement):
		for _, child := range slices.Backward(tsx.Statements(statement)) {
			later = release.byStatement(child, later)
		}
		return later
	case ast.IsIfStatement(statement):
		choice := statement.AsIfStatement()
		otherwise := later
		if choice.ElseStatement != nil {
			otherwise = release.byStatement(choice.ElseStatement, later)
		}
		return release.start.onEveryBranch(choice.Expression, release.byStatement(choice.ThenStatement, later), otherwise)
	case ast.IsReturnStatement(statement):
		return statement.Expression() != nil && release.byExpression(statement.Expression())
	case ast.IsForOfStatement(statement):
		return later || release.isList(statement.Expression()) && release.releasesItem(loopVariable(statement), statement.Statement())
	case ast.IsTryStatement(statement):
		finalizer := statement.AsTryStatement().FinallyBlock
		return release.byStatement(statement.AsTryStatement().TryBlock, later) || finalizer != nil && release.byStatement(finalizer, false)
	case ast.IsExpressionStatement(statement):
		return later || release.byExpression(statement.Expression())
	}
	return later
}

func (release effectRelease) byExpression(expression *ast.Node) bool {
	value := skipOuterExpressions(expression)
	switch {
	case ast.IsConditionalExpression(value):
		choice := value.AsConditionalExpression()
		return release.start.onEveryBranch(choice.Condition, release.byExpression(choice.WhenTrue), release.byExpression(choice.WhenFalse))
	case ast.IsBinaryExpression(value):
		return release.byOperator(value.AsBinaryExpression())
	case ast.IsVoidExpression(value) || ast.IsAwaitExpression(value):
		return release.byExpression(value.Expression())
	case ast.IsCallExpression(value):
		return release.byCall(value) || release.byList(value) || release.byCallback(value)
	}
	return false
}

func (release effectRelease) byOperator(operation *ast.BinaryExpression) bool {
	switch operation.OperatorToken.Kind {
	case ast.KindAmpersandAmpersandToken:
		return release.byExpression(operation.Left) ||
			release.start.onEveryBranch(operation.Left, release.byExpression(operation.Right), false)
	case ast.KindCommaToken:
		return release.byExpression(operation.Left) || release.byExpression(operation.Right)
	}
	return false
}

// byCallback: `setTimeout(() => clearInterval(timer))` still releases. A function that is only stored may never run.
func (release effectRelease) byCallback(call *ast.Node) bool {
	return slices.ContainsFunc(tsx.Arguments(call), func(argument *ast.Node) bool {
		callback := skipOuterExpressions(argument)
		return (ast.IsArrowFunction(callback) || ast.IsFunctionExpression(callback)) && release.byFunction(callback)
	})
}

func (release effectRelease) byCall(call *ast.Node) bool {
	return frontendlifecycle.Releases(release.site, release.method, call, release.typeChecker) ||
		release.handle != nil && frontendlifecycle.SameSnapshot(release.handle, release.releasedValue(call), release.typeChecker)
}

// releasedValue is what the call releases, when it releases a resource of this kind; nil otherwise.
func (release effectRelease) releasedValue(call *ast.Node) *ast.Node {
	name, _ := collections.CalleeName(call)
	if release.method == "clearInterval" {
		// Timeouts and intervals share one list of ids, so either function clears both.
		if !timerReleases.Has(name) || !frontendlifecycle.IsTimerGlobal(call.Expression(), release.typeChecker) {
			return nil
		}
		return astkit.RawArgument(call, 0)
	}
	callee := skipOuterExpressions(call.Expression())
	if release.method == "removeEventListener" || !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	if name == release.method || name == "unobserve" && release.method == "disconnect" && release.observesOnly(astkit.RawArgument(call, 0)) {
		return callee.Expression()
	}
	return nil
}

// observesOnly: one `unobserve` stops an observer only when that element is all it watches.
func (release effectRelease) observesOnly(element *ast.Node) bool {
	observation := release.onlyObservation()
	return observation != nil && frontendlifecycle.SameSnapshot(astkit.RawArgument(observation, 0), element, release.typeChecker)
}

// onlyObservation is the one `observe` call of the observer; nil when there are more, or when it can run more than once.
func (release effectRelease) onlyObservation() *ast.Node {
	if release.method != "disconnect" || release.handle == nil {
		return nil
	}
	var observations []*ast.Node
	collections.WalkAll(release.body, func(node *ast.Node) {
		if !ast.IsCallExpression(node) {
			return
		}
		callee := skipOuterExpressions(node.Expression())
		if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "observe" &&
			frontendlifecycle.SameValue(callee.Expression(), release.handle, release.typeChecker) {
			observations = append(observations, node)
		}
	})
	if len(observations) != 1 || repeatsInside(observations[0], release.body) {
		return nil
	}
	return observations[0]
}

// repeatsInside: the call sits in a loop or a callback of the effect, so it can run more than once.
func repeatsInside(call, body *ast.Node) bool {
	for current := tsx.Parent(call); current != nil && current != body; current = tsx.Parent(current) {
		if ast.IsFunctionLike(current) || coresyntaxast.IsLoopStatement(current) {
			return true
		}
	}
	return false
}

// listsWithResource are the lists that the effect adds the handle to, or a function that releases it.
func (release effectRelease) listsWithResource() []*ast.Node {
	var lists []*ast.Node
	collections.WalkSkippingFunctions(release.body, func(node *ast.Node) {
		if !ast.IsCallExpression(node) {
			return
		}
		callee := skipOuterExpressions(node.Expression())
		if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "push" &&
			slices.ContainsFunc(tsx.Arguments(node), release.isListed) {
			lists = append(lists, callee.Expression())
		}
	})
	return lists
}

// isListed: the added value is the resource, its handle or a function that releases it.
func (release effectRelease) isListed(added *ast.Node) bool {
	value := skipOuterExpressions(added)
	if value == release.site || release.handle != nil && frontendlifecycle.SameValue(value, release.handle, release.typeChecker) {
		return true
	}
	return (ast.IsArrowFunction(value) || ast.IsFunctionExpression(value)) && release.byFunction(value)
}

func (release effectRelease) isList(expression *ast.Node) bool {
	return slices.ContainsFunc(release.lists, func(list *ast.Node) bool {
		return frontendlifecycle.SameValue(expression, list, release.typeChecker)
	})
}

// byList: `handles.forEach((handle) => handle.disconnect())` or `timers.forEach(clearInterval)`.
func (release effectRelease) byList(call *ast.Node) bool {
	callee := skipOuterExpressions(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "forEach" || !release.isList(callee.Expression()) {
		return false
	}
	visitor := skipOuterExpressions(astkit.RawArgument(call, 0))
	if visitor == nil {
		return false
	}
	if ast.IsIdentifier(visitor) {
		return release.method == "clearInterval" && timerReleases.Has(visitor.Text())
	}
	if !ast.IsArrowFunction(visitor) && !ast.IsFunctionExpression(visitor) || len(tsx.Parameters(visitor)) == 0 {
		return false
	}
	return release.releasesItem(tsx.Parameters(visitor)[0].Name(), visitor.Body())
}

func loopVariable(loop *ast.Node) *ast.Node {
	initializer := loop.AsForInOrOfStatement().Initializer
	if !ast.IsVariableDeclarationList(initializer) {
		return nil
	}
	return initializer.AsVariableDeclarationList().Declarations.Nodes[0].Name()
}

// releasesItem: the code calls the item, or releases it the way a resource of this kind is released.
func (release effectRelease) releasesItem(item, code *ast.Node) bool {
	if item == nil || !ast.IsIdentifier(item) {
		return false
	}
	isItem := func(value *ast.Node) bool { return frontendlifecycle.SameValue(value, item, release.typeChecker) }
	released := false
	collections.WalkAll(code, func(node *ast.Node) {
		if released || !ast.IsCallExpression(node) {
			return
		}
		name, _ := collections.CalleeName(node)
		callee := skipOuterExpressions(node.Expression())
		released = isItem(callee) ||
			ast.IsPropertyAccessExpression(callee) && name == release.method && isItem(callee.Expression()) ||
			release.method == "clearInterval" && timerReleases.Has(name) && isItem(astkit.RawArgument(node, 0))
	})
	return released
}
