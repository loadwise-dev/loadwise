// Port of lib/reliability/signal-effects.ts.
package coresignal

import (
	"math"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreboundary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Signal effects that silently stop reacting or never settle: an async effect whose reactive reads come after its
// first `await` (Solid, Angular, Vue, Svelte 5), and a Solid effect that writes a signal it also reads.
type effectCallbackNode = ast.Node

type effect struct {
	call      *ast.Node
	framework coreboundary.SignalFramework
	name      string
	callback  *effectCallbackNode
}

func asyncRuleIds(framework coreboundary.SignalFramework) string {
	return string(framework) + "-async-effect-callback"
}

func asyncAdvice(framework coreboundary.SignalFramework) string {
	switch framework {
	case "angular":
		return "Read the signals before the first await, or load the data with `resource()` or `rxResource()`."
	case "solid":
		return "Read the signals before the first await, or load the data with `createResource`."
	case "svelte":
		return "Read the state before the first await and run the async work in a function the effect calls; a promise returned from `$effect` is not used as its teardown either."
	default:
		return "Read the refs before the first await, or use `watch()` with explicit sources."
	}
}

// A Solid 1.x initial value: a literal, or an array or object literal that is not a Solid 2 `{ effect, error }`
// bundle. A variable may hold a Solid 2 effect function, so it does not count.
func isInitialValue(argument *ast.Node) bool {
	value := ast.SkipOuterExpressions(argument, ast.OEKAll)
	switch value.Kind {
	case ast.KindObjectLiteralExpression:
		for _, property := range value.Properties() {
			if ast.IsSpreadAssignment(property) {
				return false
			}
			name := property.Name()
			if name == nil || !(ast.IsIdentifier(name) || ast.IsStringLiteral(name) || ast.IsNumericLiteral(name)) || name.Text() == "effect" || name.Text() == "error" {
				return false
			}
		}
		return true
	case ast.KindPrefixUnaryExpression:
		return ast.IsNumericLiteral(tsx.Unreparse(value.AsPrefixUnaryExpression().Operand))
	case ast.KindStringLiteral, ast.KindNumericLiteral, ast.KindArrayLiteralExpression, ast.KindNoSubstitutionTemplateLiteral, ast.KindTrueKeyword, ast.KindFalseKeyword, ast.KindNullKeyword:
		return true
	case ast.KindIdentifier:
		return value.Text() == "undefined"
	}
	return false
}

// Solid 2 splits an effect into a tracked compute and an untracked effect function, so only the 1.x shape, a callback
// with an optional initial value, tracks everything its callback reads.
func solidEffectName(call *ast.Node, typeChecker *checker.Checker) string {
	name, _ := collections.ImportedName(tsx.Unreparse(call.Expression()), typeChecker, coreboundary.SOLID_MODULES)
	if !slices.Contains([]string{"createEffect", "createRenderEffect", "createComputed"}, name) {
		return ""
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 1 || isInitialValue(arguments[1]) {
		return name
	}
	return ""
}

// An inline callback, or one passed by name: `createEffect(sync)` with `function sync() {}` or `const sync = () => {}`.
func effectCallback(argument *ast.Node, typeChecker *checker.Checker) *effectCallbackNode {
	value := ast.SkipOuterExpressions(argument, ast.OEKAll)
	if ast.IsIdentifier(value) {
		declaration := coreboundary.DeclarationOf(value, typeChecker)
		switch {
		case declaration != nil && ast.IsFunctionDeclaration(declaration):
			value = declaration
		case isConstAlias(declaration):
			value = ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
		default:
			return nil
		}
	}
	if !(ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) || ast.IsFunctionDeclaration(value)) || !hasBody(value) {
		return nil
	}
	return value
}

func hasBody(callback *effectCallbackNode) bool { return callback.Body() != nil }

func effectOf(call *ast.Node, typeChecker *checker.Checker, runes bool) *effect {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	callback := effectCallback(arguments[0], typeChecker)
	if callback == nil {
		return nil
	}
	if solid := solidEffectName(call, typeChecker); solid != "" {
		return &effect{call, "solid", solid, callback}
	}
	callee := tsx.Unreparse(call.Expression())
	if angular, _ := collections.ImportedName(callee, typeChecker, collections.ANGULAR_MODULES); angular == "effect" {
		return &effect{call, "angular", "effect", callback}
	}
	for _, name := range []string{"watchEffect", "watchPostEffect", "watchSyncEffect"} {
		if collections.IsVueImport(callee, typeChecker, name) {
			return &effect{call, "vue", name, callback}
		}
	}
	if runes {
		if name, _ := coreboundary.RuneName(callee, typeChecker); name == "$effect" || name == "$effect.pre" {
			return &effect{call, "svelte", name, callback}
		}
	}
	return nil
}

func readSource(node *ast.Node, framework coreboundary.SignalFramework, typeChecker *checker.Checker) (*ast.Node, string) {
	if callee := coreboundary.GetterCallee(node); callee != nil {
		return coreboundary.DeclarationOf(callee, typeChecker), ""
	}
	if ast.IsPropertyAccessExpression(node) {
		if framework == "svelte" {
			return coreboundary.DeclarationOf(node.Name(), typeChecker), ""
		}
		return coreboundary.DeclarationOf(tsx.Unreparse(node.Expression()), typeChecker), node.Name().Text()
	}
	if ast.IsElementAccessExpression(node) {
		member, ok := coresyntaxast.StaticMemberName(node)
		if !ok {
			argument := tsx.Unreparse(node.AsElementAccessExpression().ArgumentExpression)
			member = "[" + tsx.Text(ast.GetSourceFileOfNode(argument), argument) + "]"
		}
		return coreboundary.DeclarationOf(tsx.Unreparse(node.Expression()), typeChecker), member
	}
	return coreboundary.DeclarationOf(node, typeChecker), ""
}

// The sources read on every path through this scope before its first pause. The effect tracks those, so reading one again after the pause
// is the usual stale-response guard (`if (userId() === id) …`) rather than an untracked dependency.
func sourcesReadBeforePause(framework coreboundary.SignalFramework, pause coreboundary.Suspension, typeChecker *checker.Checker) map[*ast.Node]map[string]bool {
	sources := make(map[*ast.Node]map[string]bool)
	coreboundary.WalkSkippingFunctions(pause.Scope, func(node *ast.Node) {
		if node.End() > pause.End || !coreboundary.RunsUnconditionally(node, pause.Scope) || !coreboundary.IsReactiveRead(node, framework, typeChecker) {
			return
		}
		declaration, member := readSource(node, framework, typeChecker)
		if declaration == nil {
			return
		}
		if sources[declaration] == nil {
			sources[declaration] = make(map[string]bool)
		}
		sources[declaration][member] = true
	})
	return sources
}

func comparesBeforeWriting(read *ast.Node, typeChecker *checker.Checker) bool {
	target := read
	comparison := tsx.Parent(target)
	for ast.IsPropertyAccessExpression(comparison) && tsx.Unreparse(comparison.Expression()) == target {
		target = comparison
		comparison = tsx.Parent(target)
	}
	if !ast.IsCallExpression(comparison) {
		return false
	}
	arguments := tsx.Arguments(comparison)
	if len(arguments) != 2 || tsx.Unreparse(arguments[0]) != target {
		return false
	}
	if name, _ := collections.ImportedName(tsx.Unreparse(comparison.Expression()), typeChecker, []string{"lodash/isEqual", "lodash-es/isEqual"}); name != "default" {
		return false
	}
	guard := tsx.Parent(comparison)
	if !ast.IsPrefixUnaryExpression(guard) || guard.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken {
		return false
	}
	conditional := tsx.Parent(guard)
	if !ast.IsIfStatement(conditional) || tsx.Unreparse(conditional.Expression()) != guard {
		return false
	}
	first := conditional.AsIfStatement().ThenStatement
	if ast.IsBlock(first) {
		statements := tsx.Statements(first)
		if len(statements) == 0 {
			return false
		}
		first = statements[0]
	}
	if !ast.IsExpressionStatement(first) || !ast.IsBinaryExpression(tsx.Unreparse(first.Expression())) {
		return false
	}
	assignment := tsx.Unreparse(first.Expression()).AsBinaryExpression()
	left, right := tsx.Unreparse(assignment.Left), tsx.Unreparse(assignment.Right)
	value := tsx.Unreparse(arguments[1])
	sourceFile := ast.GetSourceFileOfNode(target)
	return assignment.OperatorToken.Kind == ast.KindEqualsToken && tsx.Text(sourceFile, left) == tsx.Text(sourceFile, target) && ast.IsIdentifier(value) && ast.IsIdentifier(right) && value.Text() == right.Text() && typeChecker.GetSymbolAtLocation(value) == typeChecker.GetSymbolAtLocation(right)
}

func untrackedRead(current *effect, typeChecker *checker.Checker) *ast.Node {
	body := tsx.Unreparse(current.callback.Body())
	suspensions := coreboundary.FirstSuspension(body)
	if len(suspensions) == 0 {
		return nil
	}
	// A read before a branch's await is tracked within that branch only. A branch entered
	// after an earlier suspension cannot add dependencies to the effect.
	type trackedScope struct {
		scope   *ast.Node
		sources map[*ast.Node]map[string]bool
	}
	var trackedSources []trackedScope
	for _, pause := range suspensions {
		if !coreboundary.AfterSuspension(pause.Scope, suspensions) {
			trackedSources = append(trackedSources, trackedScope{pause.Scope, sourcesReadBeforePause(current.framework, pause, typeChecker)})
		}
	}
	isTracked := func(node *ast.Node) bool {
		declaration, member := readSource(node, current.framework, typeChecker)
		if declaration == nil {
			return false
		}
		for _, tracked := range trackedSources {
			if node.Pos() >= tracked.scope.Pos() && node.End() <= tracked.scope.End() && tracked.sources[declaration][member] {
				return true
			}
		}
		return false
	}
	var read *ast.Node
	coreboundary.WalkSkippingFunctions(body, func(node *ast.Node) {
		if read != nil || !coreboundary.AfterSuspension(node, suspensions) {
			return
		}
		if !coreboundary.IsReactiveRead(node, current.framework, typeChecker) || isTracked(node) {
			return
		}
		if current.framework == "vue" && comparesBeforeWriting(node, typeChecker) {
			return
		}
		read = node
	})
	return read
}

func checkAsyncEffect(current *effect, context *rule.Context, file string) *rule.Finding {
	if !coresyntaxast.IsAsyncFunction(current.callback) {
		return nil
	}
	read := untrackedRead(current, context.Checker)
	if read == nil {
		return nil
	}
	readFile := ast.GetSourceFileOfNode(read)
	text := tsx.Text(readFile, read)
	if readFile != context.File {
		read = current.call
	}
	return coreresource.FindingAt(context.File, file, read, asyncRuleIds(current.framework),
		"`"+text+"` is read after an `await` in an async `"+current.name+"` callback, and the effect tracks only what it reads before the first await, so it does not re-run when this value changes. "+asyncAdvice(current.framework))
}

// --- solid-effect-writes-read-signal ---

// Kinds are read at call time: the native engine numbers them differently from bundled TypeScript.
func isArithmetic(kind ast.Kind) bool {
	switch kind {
	case ast.KindPlusToken, ast.KindMinusToken, ast.KindAsteriskToken, ast.KindSlashToken, ast.KindPercentToken, ast.KindAsteriskAsteriskToken:
		return true
	}
	return false
}

// The value a function returns on every run: its expression body, or the `return` that ends its block when every
// `return` in it gives a value.
func returnedValues(updater *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	body := tsx.Unreparse(updater.Body())
	if !ast.IsBlock(body) {
		return []*ast.Node{body}
	}
	statements := tsx.Statements(body)
	if len(statements) == 0 || !ast.IsReturnStatement(statements[len(statements)-1]) {
		return nil
	}
	if parameters := tsx.Parameters(updater); len(parameters) > 0 && ast.IsIdentifier(parameters[0].Name()) {
		symbol := typeChecker.GetSymbolAtLocation(parameters[0].Name())
		if symbol != nil && taintpath.IsReassigned(body, symbol, typeChecker, false, nil) {
			return nil
		}
	}
	var values []*ast.Node
	complete := true
	coreboundary.WalkSkippingFunctions(body, func(node *ast.Node) {
		if !ast.IsReturnStatement(node) {
			return
		}
		if expression := tsx.Unreparse(node.Expression()); expression != nil {
			values = append(values, expression)
		} else {
			complete = false
		}
	})
	if !complete {
		return nil
	}
	return values
}

func asUpdater(argument *ast.Node) *ast.Node {
	value := ast.SkipOuterExpressions(argument, ast.OEKAll)
	if ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) {
		return value
	}
	return nil
}

// A value that differs on every run: a new array, object, RegExp or instance, or string interpolation or arithmetic
// over the signal being written. Numbers and strings compare by value, so arithmetic over other signals settles after
// one run. Anything else, such as a literal, the getter itself or a call like `Math.min(count() + 1, 5)`, may settle,
// and the signal's equality check then stops the loop. An updater function counts by what it returns, where its
// parameter stands for the written value.
func isFreshValue(argument, getter *ast.Node, context *rule.Context, effectBody, previous *ast.Node) bool {
	value := ast.SkipOuterExpressions(argument, ast.OEKAll)
	if updater := asUpdater(value); updater != nil {
		values := returnedValues(updater, context.Checker)
		var parameter *ast.Node
		if parameters := tsx.Parameters(updater); len(parameters) > 0 {
			parameter = parameters[0]
		}
		for _, returned := range values {
			if !isFreshValue(returned, getter, context, effectBody, parameter) {
				return false
			}
		}
		return len(values) > 0
	}
	computed := ast.IsTemplateExpression(value) || (ast.IsBinaryExpression(value) && isArithmetic(value.AsBinaryExpression().OperatorToken.Kind))
	if computed {
		return readsWrittenValue(value, getter, context, previous, aliasFollowing{effectBody: effectBody, followedAliases: make(map[*ast.Node]int)})
	}
	return isNewReference(value)
}

type aliasFollowing struct {
	effectBody      *ast.Node
	aliasDepth      int
	followedAliases map[*ast.Node]int
}

// Whether `value` reads the written getter (directly, through a memo input or through a `const` holding a read, as in
// `const current = count()`) or the updater's previous value.
func readsWrittenValue(value, getter *ast.Node, context *rule.Context, previous *ast.Node, following aliasFollowing) bool {
	getters := make(map[*ast.Node]bool)
	collectGetters(value, context, getters, nil)
	if getters[getter] {
		return true
	}
	reads := false
	coreboundary.WalkSkippingFunctions(value, func(node *ast.Node) {
		if reads || !ast.IsIdentifier(node) {
			return
		}
		declaration := coreboundary.DeclarationOf(node, context.Checker)
		if previous != nil && declaration == previous {
			reads = true
			return
		}
		if following.aliasDepth < coreresource.MAX_ALIAS_DEPTH && isConstAlias(declaration) &&
			declaration.Pos() >= following.effectBody.Pos() && declaration.End() <= following.effectBody.End() &&
			isFirstFollow(declaration, following.aliasDepth+1, following.followedAliases) {
			next := following
			next.aliasDepth++
			reads = readsWrittenValue(tsx.Unreparse(declaration.Initializer()), getter, context, previous, next)
		}
	})
	return reads
}

// An alias already followed at the same or a shallower depth found no read then and would find none again. Skipping it
// keeps a chain of aliases that each repeat the one before, `const b = a + a + a`, linear instead of multiplying.
func isFirstFollow(declaration *ast.Node, depth int, followedAliases map[*ast.Node]int) bool {
	if followedDepth, seen := followedAliases[declaration]; seen && followedDepth <= depth {
		return false
	}
	followedAliases[declaration] = depth
	return true
}

func isConstAlias(declaration *ast.Node) bool {
	return declaration != nil && ast.IsVariableDeclaration(declaration) && coresyntaxast.IsConstDeclaration(declaration) && declaration.Initializer() != nil
}

func isNewReference(value *ast.Node) bool {
	return ast.IsArrayLiteralExpression(value) || ast.IsObjectLiteralExpression(value) || ast.IsNewExpression(value) || ast.IsRegularExpressionLiteral(value)
}

// `setReady(!ready())` or `setReady((ready) => !ready)`: a boolean that flips on every run never settles.
func isToggle(argument, getter *ast.Node, typeChecker *checker.Checker) bool {
	value := ast.SkipOuterExpressions(argument, ast.OEKAll)
	updater := asUpdater(value)
	negated := func(expression *ast.Node, matches func(*ast.Node) bool) bool {
		target := ast.SkipOuterExpressions(expression, ast.OEKAll)
		return ast.IsPrefixUnaryExpression(target) && target.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken && matches(ast.SkipOuterExpressions(target.AsPrefixUnaryExpression().Operand, ast.OEKAll))
	}
	if updater == nil {
		return negated(value, func(operand *ast.Node) bool { return getterDeclaration(operand, typeChecker) == getter })
	}
	parameters := tsx.Parameters(updater)
	if len(parameters) == 0 || !ast.IsIdentifier(parameters[0].Name()) {
		return false
	}
	values := returnedValues(updater, typeChecker)
	for _, returned := range values {
		if !negated(returned, func(operand *ast.Node) bool {
			return ast.IsIdentifier(operand) && coreboundary.DeclarationOf(operand, typeChecker) == parameters[0]
		}) {
			return false
		}
	}
	return len(values) > 0
}

func topLevelExpressions(statement *ast.Node) []*ast.Node {
	if ast.IsExpressionStatement(statement) || ast.IsReturnStatement(statement) {
		if expression := tsx.Unreparse(statement.Expression()); expression != nil {
			return []*ast.Node{expression}
		}
	}
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	var expressions []*ast.Node
	declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations
	for _, declaration := range declarations.Nodes {
		if initializer := tsx.Unreparse(declaration.Initializer()); initializer != nil {
			expressions = append(expressions, initializer)
		}
	}
	return expressions
}

// The calls the effect makes unconditionally on every run.
func unconditionalCalls(callback *effectCallbackNode) []*ast.Node {
	body := tsx.Unreparse(callback.Body())
	var expressions []*ast.Node
	if ast.IsBlock(body) {
		for _, statement := range tsx.Statements(body) {
			expressions = append(expressions, topLevelExpressions(statement)...)
		}
	} else {
		expressions = []*ast.Node{body}
	}
	var calls []*ast.Node
	for _, expression := range expressions {
		if call := ast.SkipOuterExpressions(expression, ast.OEKAll); ast.IsCallExpression(call) {
			calls = append(calls, call)
		}
	}
	return calls
}

// A `return` or `throw` that ends before the write can skip it; one after it, or the `return` that makes the write,
// cannot.
func mayExitBefore(callback *effectCallbackNode, write *ast.Node) bool {
	exits := false
	body := tsx.Unreparse(callback.Body())
	coreboundary.WalkSkippingFunctions(body, func(node *ast.Node) {
		if node.End() > write.Pos() {
			return
		}
		if ast.IsReturnStatement(node) || (ast.IsThrowStatement(node) && !coreboundary.IsCaughtWithin(node, body)) {
			exits = true
		}
	})
	return exits
}

func getterDeclaration(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if callee := coreboundary.GetterCallee(node); callee != nil && coreboundary.IsReactiveRead(node, "solid", typeChecker) {
		return coreboundary.DeclarationOf(callee, typeChecker)
	}
	return nil
}

// Only extract a getter from a direct arithmetic transformation with a constant offset or nonzero scale.
func memoArithmeticInput(value *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsBinaryExpression(value) {
		return nil
	}
	binary := value.AsBinaryExpression()
	left := ast.SkipOuterExpressions(binary.Left, ast.OEKAll)
	right := ast.SkipOuterExpressions(binary.Right, ast.OEKAll)
	leftLiteral := ast.IsNumericLiteral(left)
	literal, getter := right, left
	if leftLiteral {
		literal, getter = left, right
	}
	if !ast.IsNumericLiteral(literal) || getterDeclaration(getter, typeChecker) == nil {
		return nil
	}
	if memoArithmeticChanges(binary.OperatorToken.Kind, literal.Text(), leftLiteral) {
		return getter
	}
	return nil
}

func memoArithmeticChanges(operator ast.Kind, literal string, leftLiteral bool) bool {
	number, ok := jskit.ToNumber(literal)
	if !ok || math.IsInf(number, 0) || math.IsNaN(number) {
		return false
	}
	if operator == ast.KindPlusToken || operator == ast.KindMinusToken {
		return true
	}
	return number != 0 && (operator == ast.KindAsteriskToken || (!leftLiteral && operator == ast.KindSlashToken))
}

func isFreshMemoValue(value *ast.Node, context *rule.Context) bool {
	if !ast.IsNewExpression(value) {
		return isNewReference(value)
	}
	// A user constructor can return a shared object. Require the default-library Date declaration.
	constructor := ast.SkipOuterExpressions(value.Expression(), ast.OEKAll)
	if !ast.IsIdentifier(constructor) || constructor.Text() != "Date" {
		return false
	}
	if symbol := context.Checker.GetSymbolAtLocation(constructor); symbol != nil {
		for _, declaration := range symbol.Declarations {
			if reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(declaration)) {
				return true
			}
		}
	}
	return false
}

// A `createMemo` whose value changes whenever its inputs do stands for the signals it reads, so writing one of those
// signals changes the memo too. A memo that may settle, such as `count() > 5`, does not.
func memoInputs(declaration *ast.Node, context *rule.Context, getters map[*ast.Node]bool) {
	call := coreboundary.InitializerCall(declaration)
	if call == nil || len(tsx.Arguments(call)) == 0 {
		return
	}
	compute := asUpdater(tsx.Arguments(call)[0])
	// The second argument is the memo's initial value. Equality options are third.
	const memoOptionsIndex = 2
	if compute == nil || !coreboundary.KeepsDefaultEquality(call, "equals", context.Checker, memoOptionsIndex) {
		return
	}
	values := returnedValues(compute, context.Checker)
	fresh := len(values) > 0
	for i, value := range values {
		values[i] = ast.SkipOuterExpressions(value, ast.OEKAll)
		fresh = fresh && isFreshMemoValue(values[i], context)
	}
	if fresh {
		collectGetters(tsx.Unreparse(compute.Body()), context, getters, nil)
	} else if len(values) == 1 {
		if input := memoArithmeticInput(values[0], context.Checker); input != nil {
			collectGetters(input, context, getters, nil)
		}
	}
}

func collectGetters(root *ast.Node, context *rule.Context, getters map[*ast.Node]bool, suspensions []coreboundary.Suspension) {
	coreboundary.WalkSkippingFunctions(root, func(node *ast.Node) {
		if coreboundary.AfterSuspension(node, suspensions) {
			return
		}
		declaration := getterDeclaration(node, context.Checker)
		if declaration == nil || getters[declaration] {
			return
		}
		getters[declaration] = true
		memoInputs(declaration, context, getters)
	})
}

// The getter declarations the effect reads synchronously, so its writes to them schedule it again. A setter runs its
// updater function straight away, so the updater's reads are tracked too.
func trackedGetters(current *effect, writes []*ast.Node, context *rule.Context) map[*ast.Node]bool {
	getters := make(map[*ast.Node]bool)
	collectGetters(tsx.Unreparse(current.callback.Body()), context, getters, nil)
	for _, write := range writes {
		arguments := tsx.Arguments(write)
		if len(arguments) == 0 {
			continue
		}
		updater := asUpdater(arguments[0])
		if updater == nil {
			continue
		}
		body := tsx.Unreparse(updater.Body())
		var suspensions []coreboundary.Suspension
		if coresyntaxast.IsAsyncFunction(updater) {
			suspensions = coreboundary.FirstSuspension(body)
		}
		collectGetters(body, context, getters, suspensions)
	}
	return getters
}

func selfTriggeringWrite(current *effect, context *rule.Context) *ast.Node {
	if current.framework != "solid" || coresyntaxast.IsAsyncFunction(current.callback) {
		return nil
	}
	var writes []*ast.Node
	setters := make(map[*ast.Node]*coreboundary.SolidSignalBindingResult)
	for _, call := range unconditionalCalls(current.callback) {
		if len(tsx.Arguments(call)) != 1 {
			continue
		}
		setter := coreboundary.SolidSignalBinding(coreboundary.DeclarationOf(tsx.Unreparse(call.Expression()), context.Checker), context.Checker)
		if setter != nil && setter.Index == 1 {
			writes = append(writes, call)
			setters[call] = setter
		}
	}
	getters := trackedGetters(current, writes, context)
	if len(getters) == 0 {
		return nil
	}
	for _, call := range writes {
		setter := setters[call]
		// Options may set a custom `equals` that lets the write settle; a name alone does not.
		const signalOptionsIndex = 1
		if !coreboundary.KeepsDefaultEquality(setter.Call, "equals", context.Checker, signalOptionsIndex) {
			continue
		}
		getter := setter.Pattern.Elements()[0]
		if !getters[getter] {
			continue
		}
		argument := tsx.Unreparse(tsx.Arguments(call)[0])
		if !isFreshValue(argument, getter, context, tsx.Unreparse(current.callback.Body()), nil) && !isToggle(argument, getter, context.Checker) {
			continue
		}
		if !mayExitBefore(current.callback, call) {
			return call
		}
	}
	return nil
}

func checkSelfTriggeringEffect(current *effect, context *rule.Context, file string) *rule.Finding {
	write := selfTriggeringWrite(current, context)
	if write == nil {
		return nil
	}
	if ast.GetSourceFileOfNode(write) != context.File {
		write = current.call
	}
	return coreresource.FindingAt(context.File, file, write, "solid-effect-writes-read-signal",
		"`"+current.name+"` reads a signal and then sets it to a new value on every run, so the write schedules the effect again and it loops until Solid stops it with \"Potential Infinite Loop\". Derive the value with `createMemo`, read it with `untrack`, or guard the write.")
}

var frameworkMarkers = jsre.MustCompile(`solid-js|@angular\/core|vue|#imports|#app|watch(?:Post|Sync)?Effect|\$effect`, "")

func hasEffectFrameworkMarker(text string) bool {
	for _, marker := range []string{"solid-js", "@angular/core", "vue", "#imports", "#app", "watch", "$effect"} {
		if strings.Contains(text, marker) {
			return frameworkMarkers.Test(text)
		}
	}
	return false
}

func reassignedFunctions(sourceFile *ast.SourceFile, typeChecker *checker.Checker) map[*ast.Node]bool {
	reassigned := make(map[*ast.Node]bool)
	tsx.ForEachDescendant(sourceFile.AsNode(), func(node *ast.Node) {
		if ast.IsIdentifier(node) && ast.IsAssignmentTarget(node) {
			declaration := coreboundary.DeclarationOf(node, typeChecker)
			if declaration != nil && ast.IsFunctionDeclaration(declaration) {
				reassigned[declaration] = true
			}
		}
	})
	return reassigned
}

func CheckSignalEffects(context *rule.Context, file string) []*rule.Finding {
	if !hasEffectFrameworkMarker(context.File.Text()) {
		return nil
	}
	runes := coreboundary.IsRuneFile(file)
	var findings []*rule.Finding
	var reassigned map[*ast.Node]bool
	isStable := func(callback *effectCallbackNode) bool {
		if !ast.IsFunctionDeclaration(callback) {
			return true
		}
		if reassigned == nil {
			reassigned = reassignedFunctions(context.File, context.Checker)
		}
		return !reassigned[callback]
	}
	tsx.ForEachDescendant(context.File.AsNode(), func(node *ast.Node) {
		if !ast.IsCallExpression(node) {
			return
		}
		current := effectOf(node, context.Checker, runes)
		if current == nil || !isStable(current.callback) {
			return
		}
		finding := checkAsyncEffect(current, context, file)
		if finding == nil {
			finding = checkSelfTriggeringEffect(current, context, file)
		}
		if finding != nil {
			findings = append(findings, finding)
		}
	})
	return findings
}
