// Port of lib/reliability/signal-updater-flow.ts.
package coreboundary

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// CallableBody is `ArrowFunction | FunctionExpression | FunctionDeclaration | MethodDeclaration`: a node of one of
// those kinds.
type CallableBody = ast.Node

type NotificationStatus string

const (
	NotificationStatusNotified NotificationStatus = "notified"
	NotificationStatusQuiet    NotificationStatus = "quiet"
	NotificationStatusUnknown  NotificationStatus = "unknown"
)

// One mutable budget per analysis: every nested setter callback charges the same count, so sibling calls cannot
// restart the limit.
type NotificationBudget struct {
	Remaining int
}

type NotificationState struct {
	Seen *jskit.Set[*ast.Node]
	// Budget is shared by reference between copies of the state, as the TS object is.
	Budget *NotificationBudget
	// The parameter declarations that hold the same reference the signal stores, from the outer identity updater
	// down to the helper currently analyzed.
	SameValueParameters *jskit.Set[*ast.Node]
}

type UpdaterFlowContext struct {
	Updater         *CallableBody
	Target          model.ReactiveTarget
	Checker         *checker.Checker
	State           *NotificationState
	Notifies        func(node *ast.Node, target model.ReactiveTarget, typeChecker *checker.Checker, state *NotificationState) bool
	ResolveCallable func(expression *ast.Node, typeChecker *checker.Checker) *CallableBody
	IsKnownSafeCall func(call *ast.Node, target model.ReactiveTarget, updater *CallableBody, typeChecker *checker.Checker, state *NotificationState) bool
}

// How the quiet paths of a statement finish: normally, by leaving the function, by jumping out of the enclosing
// loop or switch, or by suspending at an `await`. A path that notifies sets none of them.
type flowOutcome struct {
	fallsThroughQuiet bool
	returnsQuiet      bool
	throwsQuiet       bool
	breaksQuiet       bool
	// breakLabels is nil where the TS leaves it undefined.
	breakLabels    *jskit.Set[string]
	continuesQuiet bool
	hasUnknown     bool
}

const maxUpdaterHelperVisits = 64

var synchronousWrapperNames = map[string]bool{"batch": true, "untrack": true}
var deferredCallNames = map[string]bool{
	"setTimeout":            true,
	"setInterval":           true,
	"setImmediate":          true,
	"nextTick":              true,
	"queueMicrotask":        true,
	"requestAnimationFrame": true,
	"requestIdleCallback":   true,
	"then":                  true,
	"catch":                 true,
	"finally":               true,
}

// Array iteration methods run their callback during the call itself, so a write inside one has already happened
// when the call returns. Schedulers and event subscriptions are deferred by `deferredCallNames` instead.
var synchronousCallbackMethods = map[string]bool{
	"every":         true,
	"filter":        true,
	"find":          true,
	"findIndex":     true,
	"findLast":      true,
	"findLastIndex": true,
	"flatMap":       true,
	"forEach":       true,
	"map":           true,
	"reduce":        true,
	"reduceRight":   true,
	"some":          true,
	"sort":          true,
	"toSorted":      true,
}

// A project module can export its own synchronous `nextTick`, so an import defers only when its module names a
// platform scheduler and its export is one of that module's scheduling functions.
var deferredSchedulerExports = map[string]map[string]bool{
	"node:process":         {"nextTick": true},
	"process":              {"nextTick": true},
	"node:timers":          {"setTimeout": true, "setInterval": true, "setImmediate": true},
	"timers":               {"setTimeout": true, "setInterval": true, "setImmediate": true},
	"node:timers/promises": {"setTimeout": true, "setImmediate": true},
	"timers/promises":      {"setTimeout": true, "setImmediate": true},
}

// ShortCircuitOperators ports shortCircuitOperators (syntaxKindSet): membership only.
var ShortCircuitOperators = map[ast.Kind]bool{
	ast.KindAmpersandAmpersandToken:       true,
	ast.KindBarBarToken:                   true,
	ast.KindQuestionQuestionToken:         true,
	ast.KindAmpersandAmpersandEqualsToken: true,
	ast.KindBarBarEqualsToken:             true,
	ast.KindQuestionQuestionEqualsToken:   true,
}

func quietFlow(hasUnknown bool) flowOutcome {
	return flowOutcome{fallsThroughQuiet: true, hasUnknown: hasUnknown}
}

func notifiedFlow(hasUnknown bool) flowOutcome {
	return flowOutcome{hasUnknown: hasUnknown}
}

type exitKind int

const (
	exitReturnsQuiet exitKind = iota
	exitThrowsQuiet
	exitBreaksQuiet
	exitContinuesQuiet
)

func exitFlow(kind exitKind) flowOutcome {
	return flowOutcome{
		fallsThroughQuiet: false,
		returnsQuiet:      kind == exitReturnsQuiet,
		throwsQuiet:       kind == exitThrowsQuiet,
		breaksQuiet:       kind == exitBreaksQuiet,
		continuesQuiet:    kind == exitContinuesQuiet,
		hasUnknown:        false,
	}
}

// A quiet path that continues past the statement, however it finishes.
func keepsGoing(outcome flowOutcome) bool {
	return outcome.fallsThroughQuiet ||
		outcome.returnsQuiet ||
		outcome.throwsQuiet ||
		outcome.breaksQuiet ||
		(outcome.breakLabels != nil && outcome.breakLabels.Len() > 0) ||
		outcome.continuesQuiet
}

// CreateNotificationState ports createNotificationState; updater may be nil.
func CreateNotificationState(updater *CallableBody) NotificationState {
	return NotificationState{
		Seen:                jskit.NewSet[*ast.Node](),
		Budget:              &NotificationBudget{Remaining: maxUpdaterHelperVisits},
		SameValueParameters: sameValueParametersOf(nil, updater),
	}
}

// The parameter that receives the stored value. An explicit TypeScript `this` parameter is erased and does not
// receive an argument. Nil where the TS returns undefined.
func valueParameter(updater *CallableBody) *ast.Node {
	if updater == nil {
		return nil
	}
	for _, parameter := range tsx.Parameters(updater) {
		if !isThisParameter(parameter) {
			return parameter
		}
	}
	return nil
}

func isThisParameter(parameter *ast.Node) bool {
	name := parameter.Name()
	return ast.IsIdentifier(name) && name.Text() == "this"
}

// The parameter declarations that hold the reference the signal stores: the outer updater's parameter and, once a
// helper is called with it, that helper's matching parameter. existing and updater may be nil.
func sameValueParametersOf(existing *jskit.Set[*ast.Node], updater *CallableBody) *jskit.Set[*ast.Node] {
	parameters := jskit.NewSet[*ast.Node]()
	if existing != nil {
		for _, parameter := range existing.Values() {
			parameters.Add(parameter)
		}
	}
	if first := valueParameter(updater); first != nil {
		parameters.Add(first)
	}
	return parameters
}

// WithSameValueUpdater ports withSameValueUpdater; state may be nil.
func WithSameValueUpdater(state *NotificationState, updater *CallableBody) NotificationState {
	var base NotificationState
	if state != nil {
		base = *state
	} else {
		base = CreateNotificationState(nil)
	}
	base.SameValueParameters = sameValueParametersOf(base.SameValueParameters, updater)
	return base
}

// asteriskToken is node.asteriskToken of a function-like node; nil for the kinds that have none.
func asteriskToken(node *ast.Node) *ast.Node {
	switch node.Kind {
	case ast.KindFunctionDeclaration:
		return node.AsFunctionDeclaration().AsteriskToken
	case ast.KindFunctionExpression:
		return node.AsFunctionExpression().AsteriskToken
	case ast.KindMethodDeclaration:
		return node.AsMethodDeclaration().AsteriskToken
	}
	return nil
}

// IsAnalyzableCallable ports isAnalyzableCallable; callable may be nil.
func IsAnalyzableCallable(callable *CallableBody) bool {
	if callable == nil || callable.Body() == nil || coresyntaxast.IsAsyncFunction(callable) {
		return false
	}
	if !ast.IsArrowFunction(callable) && asteriskToken(callable) != nil {
		return false
	}
	for _, parameter := range tsx.Parameters(callable) {
		if parameter.Initializer() != nil || !ast.IsIdentifier(parameter.Name()) {
			return false
		}
	}
	return true
}

// The call that runs a function expression immediately, past parentheses, `as`, `!` and `satisfies`; nil when undefined.
func ImmediatelyInvokedCall(node *ast.Node) *ast.Node {
	parent := tsx.Parent(node)
	for parent != nil &&
		(ast.IsParenthesizedExpression(parent) ||
			ast.IsAsExpression(parent) ||
			ast.IsNonNullExpression(parent) ||
			ast.IsSatisfiesExpression(parent) ||
			ast.IsTypeAssertion(parent)) {
		parent = tsx.Parent(parent)
	}
	if parent == nil || !ast.IsCallExpression(parent) || skipOuterExpressions(expressionOf(parent)) != node {
		return nil
	}
	return parent
}

// A subclass can override any member that is not private, and a static method is no exception: `this.append`
// inside an inherited static method resolves to the subclass member when the subclass owns the call.
func isOverridableMethod(node *CallableBody) bool {
	if !ast.IsMethodDeclaration(node) || ast.IsPrivateIdentifier(node.Name()) {
		return false
	}
	return ast.GetCombinedModifierFlags(node)&ast.ModifierFlagsPrivate == 0
}

// IsGeneratorCallable ports isGeneratorCallable: a generator body does not run when the function is called; only
// advancing the iterator starts it.
func IsGeneratorCallable(node *ast.Node) bool {
	return (ast.IsFunctionDeclaration(node) || ast.IsFunctionExpression(node) || ast.IsMethodDeclaration(node)) &&
		asteriskToken(node) != nil
}

// The end of the first `await` or `yield` in a function: its operand runs before the function suspends, and every
// statement after it runs only once the function resumes. ok is false where the TS returns undefined.
func firstSuspensionEnd(node *ast.Node) (int, bool) {
	earliest, found := 0, false
	var visit func(child *ast.Node)
	visit = func(child *ast.Node) {
		if child != node && ast.IsFunctionLike(child) {
			return
		}
		if (ast.IsAwaitExpression(child) || ast.IsYieldExpression(child)) && (!found || child.End() < earliest) {
			earliest, found = child.End(), true
		}
		tsx.ForEachChild(child, visit)
	}
	tsx.ForEachChild(node, visit)
	return earliest, found
}

// A function that contains an `await` or `yield` re-enters here only when it is resuming, so it suspends quietly.
func suspendingFlow(operand flowOutcome) flowOutcome {
	return flowOutcome{
		fallsThroughQuiet: false,
		returnsQuiet:      operand.fallsThroughQuiet || operand.returnsQuiet,
		throwsQuiet:       operand.throwsQuiet,
		breaksQuiet:       operand.breaksQuiet,
		continuesQuiet:    operand.continuesQuiet,
		hasUnknown:        operand.hasUnknown,
	}
}

func isDeferredCall(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := skipOuterExpressions(expressionOf(call))
	imported := securitybindings.ImportedFrom(callee, typeChecker)
	if imported != nil && imported.Exported != nil && *imported.Exported != "" {
		return deferredSchedulerExports[imported.Module][*imported.Exported]
	}
	var name *ast.Node
	if ast.IsIdentifier(callee) {
		name = callee
	} else if ast.IsPropertyAccessExpression(callee) {
		name = callee.Name()
	}
	if name == nil || !deferredCallNames[name.Text()] {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return true
	}
	return ast.GetSourceFileOfNode(symbol.ValueDeclaration).IsDeclarationFile
}

func isSynchronousWrapper(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := skipOuterExpressions(expressionOf(call))
	imported := securitybindings.ImportedFrom(callee, typeChecker)
	return imported != nil && imported.Module == "solid-js" &&
		imported.Exported != nil && *imported.Exported != "" && synchronousWrapperNames[*imported.Exported]
}

// Whether the call hands each function argument to a built-in that invokes it before returning. A project
// declaration file describes project JavaScript that can defer its callback, so only the default library counts.
func isSynchronousCallbackCall(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := skipOuterExpressions(expressionOf(call))
	if !ast.IsPropertyAccessExpression(callee) || !synchronousCallbackMethods[callee.Name().Text()] {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(callee.Name())
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	return rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(symbol.ValueDeclaration))
}

// mergeBreaks takes outcomes that may be absent (nil) and returns nil where the TS returns undefined.
func mergeBreaks(first *flowOutcome, second *flowOutcome) *jskit.Set[string] {
	if first == nil || first.breakLabels == nil {
		if second == nil {
			return nil
		}
		return second.breakLabels
	}
	if second == nil || second.breakLabels == nil {
		return first.breakLabels
	}
	merged := jskit.NewSet[string]()
	for _, label := range first.breakLabels.Values() {
		merged.Add(label)
	}
	for _, label := range second.breakLabels.Values() {
		merged.Add(label)
	}
	return merged
}

func seqFlow(first flowOutcome, next func() flowOutcome) flowOutcome {
	if !first.fallsThroughQuiet {
		return first
	}
	second := next()
	return flowOutcome{
		fallsThroughQuiet: second.fallsThroughQuiet,
		returnsQuiet:      first.returnsQuiet || second.returnsQuiet,
		throwsQuiet:       first.throwsQuiet || second.throwsQuiet,
		breaksQuiet:       first.breaksQuiet || second.breaksQuiet,
		breakLabels:       mergeBreaks(&first, &second),
		continuesQuiet:    first.continuesQuiet || second.continuesQuiet,
		hasUnknown:        first.hasUnknown || second.hasUnknown,
	}
}

func branchFlow(left flowOutcome, right flowOutcome) flowOutcome {
	return flowOutcome{
		fallsThroughQuiet: left.fallsThroughQuiet || right.fallsThroughQuiet,
		returnsQuiet:      left.returnsQuiet || right.returnsQuiet,
		throwsQuiet:       left.throwsQuiet || right.throwsQuiet,
		breaksQuiet:       left.breaksQuiet || right.breaksQuiet,
		breakLabels:       mergeBreaks(&left, &right),
		continuesQuiet:    left.continuesQuiet || right.continuesQuiet,
		hasUnknown:        left.hasUnknown || right.hasUnknown,
	}
}

// Every path that enters the `finally` block runs it, and its own completion replaces the one the body was
// carrying, so those exits count on every entered path and not only when the body falls through.
func composeFinally(body flowOutcome, fin flowOutcome) flowOutcome {
	resumes := fin.fallsThroughQuiet
	entered := keepsGoing(body)
	replaced := func(bodyValue bool, finValue bool) bool {
		return (bodyValue && resumes) || (entered && finValue)
	}
	var bodyForBreaks, finForBreaks *flowOutcome
	if resumes {
		bodyForBreaks = &body
	}
	if entered {
		finForBreaks = &fin
	}
	return flowOutcome{
		fallsThroughQuiet: body.fallsThroughQuiet && resumes,
		returnsQuiet:      replaced(body.returnsQuiet, fin.returnsQuiet),
		throwsQuiet:       replaced(body.throwsQuiet, fin.throwsQuiet),
		breaksQuiet:       replaced(body.breaksQuiet, fin.breaksQuiet),
		breakLabels:       mergeBreaks(bodyForBreaks, finForBreaks),
		continuesQuiet:    replaced(body.continuesQuiet, fin.continuesQuiet),
		hasUnknown:        body.hasUnknown || fin.hasUnknown,
	}
}

func analyzeTryFlow(node *ast.Node, ctx UpdaterFlowContext) flowOutcome {
	statement := node.AsTryStatement()
	tryFlow := analyzeNodeFlow(statement.TryBlock, ctx)
	afterTry := tryFlow
	if statement.CatchClause != nil && tryFlow.throwsQuiet {
		catchFlow := analyzeNodeFlow(statement.CatchClause.AsCatchClause().Block, ctx)
		// The throwing path continues in the `catch`; every other quiet completion keeps its own kind.
		afterTry = flowOutcome{
			fallsThroughQuiet: tryFlow.fallsThroughQuiet || catchFlow.fallsThroughQuiet,
			returnsQuiet:      tryFlow.returnsQuiet || catchFlow.returnsQuiet,
			throwsQuiet:       catchFlow.throwsQuiet,
			breaksQuiet:       tryFlow.breaksQuiet || catchFlow.breaksQuiet,
			breakLabels:       mergeBreaks(&tryFlow, &catchFlow),
			continuesQuiet:    tryFlow.continuesQuiet || catchFlow.continuesQuiet,
			hasUnknown:        tryFlow.hasUnknown || catchFlow.hasUnknown,
		}
	}
	if statement.FinallyBlock != nil {
		return composeFinally(afterTry, analyzeNodeFlow(statement.FinallyBlock, ctx))
	}
	return afterTry
}

func analyzeCallFlow(node *ast.Node, ctx UpdaterFlowContext) flowOutcome {
	argsFlow := analyzeNodeFlow(expressionOf(node), ctx)
	arguments := tsx.Arguments(node)
	for _, argument := range arguments {
		argsFlow = seqFlow(argsFlow, func() flowOutcome { return analyzeNodeFlow(argument, ctx) })
	}
	return seqFlow(argsFlow, func() flowOutcome {
		// The setter runs only after its argument and updater complete, so the notification follows their flow.
		if ctx.Notifies(node, ctx.Target, ctx.Checker, ctx.State) {
			return notifiedFlow(false)
		}
		if isDeferredCall(node, ctx.Checker) {
			return quietFlow(false)
		}
		if isSynchronousWrapper(node, ctx.Checker) {
			var wrapped *CallableBody
			if len(arguments) > 0 {
				wrapped = ctx.ResolveCallable(arguments[0], ctx.Checker)
			}
			return analyzeHelperFlow(wrapped, ctx, nil)
		}
		if isSynchronousCallbackCall(node, ctx.Checker) {
			return analyzeCallbackFlow(node, ctx)
		}
		if ctx.IsKnownSafeCall(node, ctx.Target, ctx.Updater, ctx.Checker, ctx.State) {
			return quietFlow(false)
		}
		return analyzeHelperFlow(ctx.ResolveCallable(expressionOf(node), ctx.Checker), ctx, node)
	})
}

// Each function argument of a synchronous callback API runs during the call, in argument order.
func analyzeCallbackFlow(node *ast.Node, ctx UpdaterFlowContext) flowOutcome {
	outcome := quietFlow(false)
	for _, argument := range tsx.Arguments(node) {
		outcome = seqFlow(outcome, func() flowOutcome {
			return analyzeHelperFlow(ctx.ResolveCallable(argument, ctx.Checker), ctx, nil)
		})
	}
	return outcome
}

// helper and call may be nil.
func analyzeHelperFlow(helper *CallableBody, ctx UpdaterFlowContext, call *ast.Node) flowOutcome {
	if helper == nil || helper.Body() == nil || !IsAnalyzableCallable(helper) || isOverridableMethod(helper) {
		return quietFlow(true)
	}
	state := ctx.State
	if call != nil {
		bound := *ctx.State
		bound.SameValueParameters = bindHelperParameters(ctx.State, helper, call, ctx.Checker)
		state = &bound
	}
	helperContext := ctx
	helperContext.Updater = helper
	helperContext.State = state
	flow := analyzeUpdater(helperContext, nil)
	if !keepsGoing(flow) && !flow.hasUnknown {
		return notifiedFlow(false)
	}
	// From the caller's side the helper's `return` is a normal completion; a helper that always throws throws here.
	return flowOutcome{
		fallsThroughQuiet: flow.fallsThroughQuiet || flow.returnsQuiet,
		returnsQuiet:      false,
		throwsQuiet:       flow.throwsQuiet,
		breaksQuiet:       false,
		continuesQuiet:    false,
		hasUnknown:        flow.hasUnknown,
	}
}

func bindHelperParameters(state *NotificationState, helper *CallableBody, call *ast.Node, typeChecker *checker.Checker) *jskit.Set[*ast.Node] {
	bound := jskit.NewSet(state.SameValueParameters.Values()...)
	parameters := []*ast.Node{}
	for _, parameter := range tsx.Parameters(helper) {
		if !isThisParameter(parameter) {
			parameters = append(parameters, parameter)
		}
	}
	for index, argument := range tsx.Arguments(call) {
		if index >= len(parameters) {
			continue
		}
		parameter := parameters[index]
		declaration := parameterDeclaration(argument, typeChecker)
		// A rest parameter is a fresh array, not the stored reference itself.
		if parameter.AsParameterDeclaration().DotDotDotToken == nil && declaration != nil && bound.Has(declaration) {
			bound.Add(parameter)
		}
	}
	return bound
}

// parameterDeclaration returns nil where the TS returns undefined.
func parameterDeclaration(argument *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := UnwrapStableAlias(argument, typeChecker, nil)
	if !ast.IsIdentifier(value) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(value)
	if symbol == nil {
		return nil
	}
	if symbol.ValueDeclaration != nil {
		return symbol.ValueDeclaration
	}
	return firstDeclaration(symbol)
}

func analyzeChildrenFlow(node *ast.Node, ctx UpdaterFlowContext) flowOutcome {
	outcome := quietFlow(false)
	children := []*ast.Node{}
	tsx.ForEachChild(node, func(child *ast.Node) {
		children = append(children, child)
	})
	for _, child := range children {
		outcome = seqFlow(outcome, func() flowOutcome { return analyzeNodeFlow(child, ctx) })
	}
	return outcome
}

func analyzeIterationFlow(node *ast.Node, ctx UpdaterFlowContext) flowOutcome {
	// A `for await` awaits its first value, so the body runs only once the function has suspended.
	if ast.IsForOfStatement(node) && node.AsForInOrOfStatement().AwaitModifier != nil {
		return suspendingFlow(analyzeNodeFlow(node.Expression(), ctx))
	}
	if ast.IsDoStatement(node) {
		return analyzeDoFlow(node, ctx)
	}
	// A `for` initializer, a loop condition and a `for…of`/`for…in` iterable run before the loop can exit, so a
	// notification there holds for every path. The body may run zero times, and a `for` increment only runs after it.
	outcome := quietFlow(false)
	skippable := quietFlow(false)
	var incrementor *ast.Node
	if ast.IsForStatement(node) {
		incrementor = tsx.Unreparse(node.AsForStatement().Incrementor)
	}
	body := tsx.Unreparse(node.Statement())
	tsx.ForEachChild(node, func(child *ast.Node) {
		if child != body && !(incrementor != nil && child == incrementor) {
			outcome = seqFlow(outcome, func() flowOutcome { return analyzeNodeFlow(child, ctx) })
			return
		}
		// The body and the `for` increment are unreachable once a mandatory part ends the path.
		childFlow := quietFlow(false)
		if outcome.fallsThroughQuiet {
			childFlow = analyzeNodeFlow(child, ctx)
		}
		skippable = flowOutcome{
			fallsThroughQuiet: true,
			returnsQuiet:      skippable.returnsQuiet || childFlow.returnsQuiet,
			throwsQuiet:       skippable.throwsQuiet || childFlow.throwsQuiet,
			breaksQuiet:       skippable.breaksQuiet || childFlow.breaksQuiet,
			breakLabels:       mergeBreaks(&skippable, &childFlow),
			continuesQuiet:    skippable.continuesQuiet || childFlow.continuesQuiet,
			hasUnknown:        skippable.hasUnknown || childFlow.hasUnknown,
		}
	})
	loopFlow := outcome
	if outcome.fallsThroughQuiet {
		loopFlow = branchFlow(outcome, skippable)
	}
	// A `break` leaves the loop and continues after it; `continue` only reaches the next iteration.
	loopFlow.fallsThroughQuiet = loopFlow.fallsThroughQuiet || loopFlow.breaksQuiet || loopFlow.continuesQuiet
	loopFlow.breaksQuiet = false
	loopFlow.continuesQuiet = false
	return loopFlow
}

// A `do` loop runs its body before the condition can exit, so its first iteration is not a path that skips it.
// A `break` leaves before the condition; `continue` and normal completion still evaluate it.
func analyzeDoFlow(node *ast.Node, ctx UpdaterFlowContext) flowOutcome {
	bodyFlow := analyzeNodeFlow(node.Statement(), ctx)
	conditionReached := bodyFlow.fallsThroughQuiet || bodyFlow.continuesQuiet
	var loopFlow flowOutcome
	if conditionReached {
		entered := bodyFlow
		entered.fallsThroughQuiet = true
		entered.breaksQuiet = false
		entered.continuesQuiet = false
		loopFlow = seqFlow(entered, func() flowOutcome { return analyzeNodeFlow(node.Expression(), ctx) })
	} else {
		loopFlow = bodyFlow
		loopFlow.continuesQuiet = false
	}
	if bodyFlow.breaksQuiet {
		loopFlow.fallsThroughQuiet = true
		loopFlow.breaksQuiet = false
	}
	return loopFlow
}

func analyzeSwitchFlow(node *ast.Node, ctx UpdaterFlowContext) flowOutcome {
	clauses := node.AsSwitchStatement().CaseBlock.AsCaseBlock().Clauses.Nodes
	// The matching search evaluates case expressions in order, so the first `case` expression runs on every path that
	// reaches the switch. Later expressions only run when the earlier cases did not match.
	var firstCase *ast.Node
	for _, clause := range clauses {
		if ast.IsCaseClause(clause) {
			firstCase = clause
			break
		}
	}
	return seqFlow(analyzeNodeFlow(node.Expression(), ctx), func() flowOutcome {
		firstCaseFlow := quietFlow(false)
		if firstCase != nil {
			firstCaseFlow = analyzeNodeFlow(firstCase.Expression(), ctx)
		}
		return seqFlow(firstCaseFlow, func() flowOutcome {
			suffixes := make([]flowOutcome, len(clauses))
			hasDefault := false
			for index := len(clauses) - 1; index >= 0; index-- {
				clause := clauses[index]
				if ast.IsDefaultClause(clause) {
					hasDefault = true
				}
				flow := analyzeStatementsFlow(tsx.Statements(clause), 0, ctx)
				// A clause that completes normally runs the next clause's statements, so a notification the clause falls into
				// still runs on that path; an explicit `break` cannot.
				if index+1 < len(clauses) {
					next := suffixes[index+1]
					suffixes[index] = seqFlow(flow, func() flowOutcome { return next })
				} else {
					suffixes[index] = flow
				}
			}
			outcome := quietFlow(false)
			outcome.fallsThroughQuiet = !hasDefault
			for _, suffix := range suffixes {
				outcome = branchFlow(outcome, suffix)
			}
			// A `break` that leaves the switch continues after it.
			if outcome.breaksQuiet {
				outcome.fallsThroughQuiet = true
				outcome.breaksQuiet = false
			}
			return outcome
		})
	})
}

// analyzeStatementFlow returns false in its second result where the TS returns undefined.
func analyzeStatementFlow(node *ast.Node, ctx UpdaterFlowContext) (flowOutcome, bool) {
	if ast.IsBlock(node) {
		return analyzeStatementsFlow(tsx.Statements(node), 0, ctx), true
	}
	if ast.IsBreakStatement(node) {
		label := node.Label()
		if label == nil {
			return exitFlow(exitBreaksQuiet), true
		}
		notified := notifiedFlow(false)
		notified.breakLabels = jskit.NewSet(label.Text())
		return notified, true
	}
	if ast.IsLabeledStatement(node) {
		labelText := node.Label().Text()
		inner := analyzeNodeFlow(node.Statement(), ctx)
		if inner.breakLabels == nil || !inner.breakLabels.Has(labelText) {
			return inner, true
		}
		breakLabels := jskit.NewSet(inner.breakLabels.Values()...)
		breakLabels.Delete(labelText)
		inner.fallsThroughQuiet = true
		inner.breakLabels = breakLabels
		return inner, true
	}
	if ast.IsContinueStatement(node) {
		return exitFlow(exitContinuesQuiet), true
	}
	if ast.IsReturnStatement(node) {
		expression := quietFlow(false)
		if node.Expression() != nil {
			expression = analyzeNodeFlow(node.Expression(), ctx)
		}
		return flowOutcome{
			fallsThroughQuiet: false,
			returnsQuiet:      expression.fallsThroughQuiet || expression.returnsQuiet,
			throwsQuiet:       expression.throwsQuiet,
			breaksQuiet:       expression.breaksQuiet,
			continuesQuiet:    expression.continuesQuiet,
			hasUnknown:        expression.hasUnknown,
		}, true
	}
	if ast.IsThrowStatement(node) {
		expression := analyzeNodeFlow(node.Expression(), ctx)
		return flowOutcome{
			fallsThroughQuiet: false,
			returnsQuiet:      expression.returnsQuiet,
			throwsQuiet:       expression.fallsThroughQuiet || expression.throwsQuiet,
			breaksQuiet:       expression.breaksQuiet,
			continuesQuiet:    expression.continuesQuiet,
			hasUnknown:        expression.hasUnknown,
		}, true
	}
	if ast.IsIfStatement(node) {
		branch := node.AsIfStatement()
		return seqFlow(analyzeNodeFlow(branch.Expression, ctx), func() flowOutcome {
			// The then branch is analyzed first: both share one visit budget.
			thenFlow := analyzeNodeFlow(branch.ThenStatement, ctx)
			elseFlow := quietFlow(false)
			if branch.ElseStatement != nil {
				elseFlow = analyzeNodeFlow(branch.ElseStatement, ctx)
			}
			return branchFlow(thenFlow, elseFlow)
		}), true
	}
	if ast.IsTryStatement(node) {
		return analyzeTryFlow(node, ctx), true
	}
	if ast.IsIterationStatement(node, false) {
		return analyzeIterationFlow(node, ctx), true
	}
	if ast.IsSwitchStatement(node) {
		return analyzeSwitchFlow(node, ctx), true
	}
	return flowOutcome{}, false
}

func analyzeNodeFlow(node *ast.Node, ctx UpdaterFlowContext) flowOutcome {
	if ast.IsFunctionLike(node) {
		return quietFlow(false)
	}
	if !ast.IsCallExpression(node) && ctx.Notifies(node, ctx.Target, ctx.Checker, ctx.State) {
		return notifiedFlow(false)
	}
	if statementFlow, ok := analyzeStatementFlow(node, ctx); ok {
		return statementFlow
	}
	if ast.IsConditionalExpression(node) {
		conditional := node.AsConditionalExpression()
		return seqFlow(analyzeNodeFlow(conditional.Condition, ctx), func() flowOutcome {
			return branchFlow(analyzeNodeFlow(conditional.WhenTrue, ctx), analyzeNodeFlow(conditional.WhenFalse, ctx))
		})
	}
	if ast.IsBinaryExpression(node) && ShortCircuitOperators[node.AsBinaryExpression().OperatorToken.Kind] {
		binary := node.AsBinaryExpression()
		return seqFlow(analyzeNodeFlow(binary.Left, ctx), func() flowOutcome {
			return branchFlow(analyzeNodeFlow(binary.Right, ctx), quietFlow(false))
		})
	}
	if ast.IsCallExpression(node) {
		return analyzeCallFlow(node, ctx)
	}
	if ast.IsAwaitExpression(node) || ast.IsYieldExpression(node) {
		operand := quietFlow(false)
		if node.Expression() != nil {
			operand = analyzeNodeFlow(node.Expression(), ctx)
		}
		return suspendingFlow(operand)
	}
	return analyzeChildrenFlow(node, ctx)
}

func analyzeStatementsFlow(statements []*ast.Node, startIndex int, ctx UpdaterFlowContext) flowOutcome {
	outcome := quietFlow(false)
	for index := startIndex; index < len(statements) && outcome.fallsThroughQuiet; index++ {
		statement := statements[index]
		outcome = seqFlow(outcome, func() flowOutcome { return analyzeNodeFlow(statement, ctx) })
	}
	return outcome
}

// A quiet throw out of the `try` block continues in its `catch`; a finalizer then runs on the way out.
func afterTryFlow(outcome flowOutcome, child *ast.Node, node *ast.Node, ctx UpdaterFlowContext) flowOutcome {
	statement := node.AsTryStatement()
	pending := outcome
	if child == statement.TryBlock && statement.CatchClause != nil && pending.throwsQuiet {
		caught := analyzeNodeFlow(statement.CatchClause.AsCatchClause().Block, ctx)
		pending = flowOutcome{
			fallsThroughQuiet: pending.fallsThroughQuiet || caught.fallsThroughQuiet,
			returnsQuiet:      pending.returnsQuiet || caught.returnsQuiet,
			throwsQuiet:       caught.throwsQuiet,
			breaksQuiet:       pending.breaksQuiet || caught.breaksQuiet,
			breakLabels:       mergeBreaks(&pending, &caught),
			continuesQuiet:    pending.continuesQuiet || caught.continuesQuiet,
			hasUnknown:        pending.hasUnknown || caught.hasUnknown,
		}
	}
	if (child == statement.TryBlock || child == statement.CatchClause) && statement.FinallyBlock != nil {
		return composeFinally(pending, analyzeNodeFlow(statement.FinallyBlock, ctx))
	}
	return pending
}

func analyzeAfterNode(afterNode *ast.Node, ctx UpdaterFlowContext) flowOutcome {
	outcome := quietFlow(false)
	child, parent := afterNode, tsx.Parent(afterNode)
	for parent != nil && child != ctx.Updater {
		if ast.IsBlock(parent) {
			statements := tsx.Statements(parent)
			index := -1
			for position, statement := range statements {
				if statement == child {
					index = position
					break
				}
			}
			if index != -1 {
				outcome = seqFlow(outcome, func() flowOutcome { return analyzeStatementsFlow(statements, index+1, ctx) })
			}
		} else if ast.IsBinaryExpression(parent) &&
			parent.AsBinaryExpression().OperatorToken.Kind == ast.KindCommaToken &&
			tsx.Unreparse(parent.AsBinaryExpression().Left) == child {
			// The comma's right operand is evaluated next, in the same statement.
			right := parent.AsBinaryExpression().Right
			outcome = seqFlow(outcome, func() flowOutcome { return analyzeNodeFlow(right, ctx) })
		} else if ast.IsThrowStatement(parent) && tsx.Unreparse(parent.Expression()) == child && outcome.fallsThroughQuiet {
			// The operand of a throw completes first; a quiet completion there still leaves the statement as a throw.
			outcome.fallsThroughQuiet = false
			outcome.throwsQuiet = true
		} else if ast.IsTryStatement(parent) {
			outcome = afterTryFlow(outcome, child, parent, ctx)
		}
		// A pending return, throw, break or continue still runs the enclosing finalizers; only a notified path stops.
		if !keepsGoing(outcome) {
			break
		}
		child, parent = parent, tsx.Parent(parent)
	}
	return outcome
}

// The quiet outcome of one updater. The TypeScript can also give undefined, which its code never does.
func analyzeUpdater(ctx UpdaterFlowContext, afterNode *ast.Node) flowOutcome {
	updater, state := ctx.Updater, ctx.State
	if updater.Body() == nil {
		return quietFlow(false)
	}
	// Re-entry: a recursive call notifies whenever the recursion reaches a notification, so treating it as notified
	// keeps the analysis from inventing a quiet path around the recursion. An exhausted budget is unknown instead.
	if state.Seen.Has(updater) {
		return notifiedFlow(false)
	}
	if state.Budget.Remaining <= 0 {
		return quietFlow(true)
	}
	state.Budget.Remaining--
	state.Seen.Add(updater)
	var outcome flowOutcome
	if afterNode != nil {
		outcome = analyzeAfterNode(afterNode, ctx)
	} else {
		outcome = analyzeNodeFlow(updater.Body(), ctx)
	}
	state.Seen.Delete(updater)
	return outcome
}

// Synchronous notifications on the updater's direct path protect readers from stale state; deferred callbacks do not.
// afterNode may be nil.
func UpdaterNotifies(ctx UpdaterFlowContext, afterNode *ast.Node) NotificationStatus {
	outcome := analyzeUpdater(ctx, afterNode)
	if !keepsGoing(outcome) && !outcome.hasUnknown {
		return NotificationStatusNotified
	}
	if outcome.hasUnknown {
		return NotificationStatusUnknown
	}
	return NotificationStatusQuiet
}
