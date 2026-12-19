// Port of lib/reliability/react-state-setter.ts.
package corejsonworking

import (
	"math"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreresource"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreresource2"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

type StateSetter struct {
	// InitialValue is nil when undefined.
	InitialValue *ast.Node
	SetterSymbol *ast.Symbol
	// StateSymbol is nil when undefined.
	StateSymbol *ast.Symbol
}

// `const [items, setItems] = useState(...)` -> the symbols of `items` and `setItems`.
func stateSetterOf(declaration *ast.Node, typeChecker *checker.Checker) *StateSetter {
	if !ast.IsVariableDeclaration(declaration) || !ast.IsArrayBindingPattern(declaration.Name()) {
		return nil
	}
	var initializer *ast.Node
	if declaration.Initializer() != nil {
		initializer = coresyntaxast.WithoutParentheses(tsx.Unreparse(declaration.Initializer()))
	}
	if initializer == nil || !ast.IsCallExpression(initializer) {
		return nil
	}
	if name, found := collections.ImportedName(expressionOf(initializer), typeChecker, collections.REACT_MODULES); !found || name != "useState" {
		return nil
	}
	elements := declaration.Name().Elements()
	if len(elements) < 2 {
		return nil
	}
	stateElement, setterElement := elements[0], elements[1]
	// An array binding hole is a binding element without a name here; TypeScript has an omitted expression.
	if !ast.IsBindingElement(setterElement) || setterElement.Name() == nil || !ast.IsIdentifier(setterElement.Name()) {
		return nil
	}
	setterSymbol := typeChecker.GetSymbolAtLocation(setterElement.Name())
	if setterSymbol == nil {
		return nil
	}
	var stateSymbol *ast.Symbol
	if ast.IsBindingElement(stateElement) && stateElement.Name() != nil && ast.IsIdentifier(stateElement.Name()) {
		stateSymbol = typeChecker.GetSymbolAtLocation(stateElement.Name())
	}
	return &StateSetter{SetterSymbol: setterSymbol, StateSymbol: stateSymbol, InitialValue: argumentAt(initializer, 0)}
}

// Identifiers a file assigns to, by name. Kept per file so each call does not walk the whole file again; symbols are
// resolved on lookup because they belong to one checker.
var assignedNamesByFile = rule.NewKey[map[*ast.SourceFile]*identifiersByName]("R-rel-core-json-working.assignedNamesByFile")

func assignedIdentifiers(sourceFile *ast.SourceFile, typeChecker *checker.Checker) *identifiersByName {
	cache := assignedNamesByFile.InChecker(typeChecker, func() map[*ast.SourceFile]*identifiersByName {
		return map[*ast.SourceFile]*identifiersByName{}
	})
	if cached, found := cache[sourceFile]; found {
		return cached
	}
	assigned := &identifiersByName{}
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && ast.IsAssignmentTarget(node) {
			assigned.add(node)
		}
		return false
	}, nil)
	cache[sourceFile] = assigned
	return assigned
}

// In a loop around both, source order does not show which runs first: the next pass starts over.
func sharesLoop(first *ast.Node, second *ast.Node) bool {
	return tsx.FindAncestor(first, func(node *ast.Node) bool {
		return coresyntaxast.IsLoopStatement(node) && node.Pos() <= second.Pos() && second.End() <= node.End()
	}) != nil
}

// A binding this file declares once and never writes holds one value. An import is a live view of another module.
func isStableBinding(name *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return false
	}
	declaration := symbol.Declarations[0]
	if ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(name) {
		return false
	}
	if ast.IsImportSpecifier(declaration) || ast.IsImportClause(declaration) || ast.IsNamespaceImport(declaration) {
		return false
	}
	if ast.IsImportEqualsDeclaration(declaration) {
		return false
	}
	for _, target := range assignedIdentifiers(ast.GetSourceFileOfNode(name), typeChecker).named(name.Text()) {
		if writtenSymbol(target, typeChecker) == symbol {
			return false
		}
	}
	return true
}

// A write cannot have replaced the setter yet when it is a later statement of a block that is running the call.
func isWrittenAfter(call *ast.Node, target *ast.Node) bool {
	statement := assignmentStatementOf(target, tsx.FindAncestor(call, ast.IsFunctionLike))
	if statement == nil || !ast.IsBlock(tsx.Parent(statement)) || sharesLoop(call, target) {
		return false
	}
	return tsx.FindAncestor(call, func(node *ast.Node) bool {
		return tsx.Parent(node) == tsx.Parent(statement) && node.End() <= statement.Pos()
	}) != nil
}

func writtenSymbol(target *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	parent := tsx.Parent(target)
	if ast.IsShorthandPropertyAssignment(parent) && parent.Name() == target {
		return typeChecker.GetShorthandAssignmentValueSymbol(parent)
	}
	return typeChecker.GetSymbolAtLocation(target)
}

// The `useState` setter is a function, so `||=` and `??=` leave it in place for as long as the binding still holds it.
// Every other write is checked on its own, so one that already replaced the setter still counts.
func keepsFunctionValue(target *ast.Node) bool {
	assignment := tsx.FindAncestor(target, ast.IsBinaryExpression)
	if assignment == nil || unwrapped(assignment.AsBinaryExpression().Left) != target {
		return false
	}
	operator := assignment.AsBinaryExpression().OperatorToken.Kind
	return operator == ast.KindBarBarEqualsToken || operator == ast.KindQuestionQuestionEqualsToken
}

// Whether each run of `block` that goes on past the statement holding `call` has made the call.
func isAlwaysCalledIn(call *ast.Node, block *ast.Node) bool {
	stopped := tsx.FindAncestor(tsx.Parent(call), func(node *ast.Node) bool {
		if node == block {
			return true
		}
		if ast.IsBinaryExpression(node) {
			return node.AsBinaryExpression().OperatorToken.Kind != ast.KindCommaToken
		}
		return !(ast.IsBlock(node) ||
			ast.IsExpressionStatement(node) ||
			ast.IsVariableStatement(node) ||
			ast.IsVariableDeclarationList(node) ||
			ast.IsVariableDeclaration(node) ||
			ast.IsAwaitExpression(node) ||
			ast.IsVoidExpression(node) ||
			ast.IsParenthesizedExpression(node))
	})
	return stopped == block
}

// The direct calls of a function through the name it is declared with, or where it is written.
func directCallsOf(callee *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	holder := callee
	if !ast.IsFunctionDeclaration(callee) {
		holder = tsx.Parent(callee)
	}
	if !ast.IsFunctionDeclaration(holder) && !ast.IsVariableDeclaration(holder) {
		return []*ast.Node{}
	}
	name := holder.Name()
	if name == nil || !ast.IsIdentifier(name) {
		return []*ast.Node{}
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	calls := []*ast.Node{}
	relmisc.WalkNodes(ast.GetSourceFileOfNode(name).AsNode(), func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) || !ast.IsIdentifier(expressionOf(node)) || expressionOf(node).Text() != name.Text() {
			return false
		}
		if typeChecker.GetSymbolAtLocation(expressionOf(node)) == symbol {
			calls = append(calls, node)
		}
		return false
	}, nil)
	return calls
}

// Whether the file shows the function around `node` running again within one run of `owner`, each of which makes new
// bindings of what it declares: a second call, a call in a loop, or a direct self-call. A function the file only hands
// on, such as an event handler, is not counted: its first run may still call the original setter.
func isShownToRepeat(node *ast.Node, owner *ast.Node, typeChecker *checker.Checker) bool {
	visited := map[*ast.Node]bool{}
	current := node
	for {
		enclosing := tsx.FindAncestor(tsx.Parent(current), ast.IsFunctionLike)
		if enclosing == nil || enclosing == owner {
			return false
		}
		// A cycle in the call graph can run entirely on paths that bypass the setter replacement.
		if visited[enclosing] {
			return false
		}
		visited[enclosing] = true
		calls := directCallsOf(enclosing, typeChecker)
		if len(calls) == 0 {
			return false
		}
		call := calls[0]
		if len(calls) > 1 || (enclosing.Pos() <= call.Pos() && call.End() <= enclosing.End()) {
			return true
		}
		for outer := call; outer != nil; outer = tsx.Parent(outer) {
			if ast.IsFunctionLike(outer) {
				break
			}
			if coresyntaxast.IsLoopStatement(outer) {
				return true
			}
		}
		current = call
	}
}

// A later write cannot have run before `call` in the same run. An earlier run may have skipped the call and still made
// the write, unless every run that writes has made the call first.
func isReplacedOnlyAfter(call *ast.Node, target *ast.Node, declaration *ast.Node, typeChecker *checker.Checker) bool {
	if !isWrittenAfter(call, target) {
		return false
	}
	if statement := assignmentStatementOf(target, tsx.FindAncestor(call, ast.IsFunctionLike)); statement != nil {
		if block := tsx.Parent(statement); block != nil && isAlwaysCalledIn(call, block) {
			return true
		}
	}
	return !isShownToRepeat(call, tsx.FindAncestor(declaration, ast.IsFunctionLike), typeChecker)
}

// A `let` or `var` setter that may be replaced before `call` runs is not trusted to be the `useState` setter.
// A redeclared `var` has more than one declaration on its symbol.
func keepsSetter(declaration *ast.Node, call *ast.Node, setter *ast.Node, typeChecker *checker.Checker) bool {
	if isConstList(declaration.Parent) {
		return true
	}
	symbol := typeChecker.GetSymbolAtLocation(setter)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return false
	}
	for _, target := range assignedIdentifiers(ast.GetSourceFileOfNode(declaration), typeChecker).named(setter.Text()) {
		if writtenSymbol(target, typeChecker) == symbol &&
			!keepsFunctionValue(target) &&
			!isReplacedOnlyAfter(call, target, declaration, typeChecker) {
			return false
		}
	}
	return true
}

// Whether `callback` may have suspended before `call`: an `await` comes first, or a loop leads from one back to it.
func followsSuspension(call *ast.Node, callback *ast.Node) bool {
	var suspendsFirst func(node *ast.Node) bool
	suspendsFirst = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		isSuspension := ast.IsAwaitExpression(node) || (ast.IsForOfStatement(node) && node.AsForInOrOfStatement().AwaitModifier != nil)
		if isSuspension && (node.End() <= call.Pos() || sharesLoop(node, call)) {
			return true
		}
		return tsx.ForEachChildUntil(node, suspendsFirst)
	}
	return tsx.ForEachChildUntil(callback, suspendsFirst)
}

// The built-in `Promise.all([...])` or `allSettled` call that lists `value` in a literal array.
func aggregationListing(value *ast.Node, typeChecker *checker.Checker) *ast.Node {
	list := tsx.Parent(value)
	if !ast.IsArrayLiteralExpression(list) {
		return nil
	}
	argument := coreresource2.OutermostWrapper(list)
	call := tsx.Parent(argument)
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) == 0 || tsx.Unreparse(tsx.Arguments(call)[0]) != argument {
		return nil
	}
	if coreresource2.IsPromiseAggregation(call, typeChecker) {
		return call
	}
	return nil
}

// Where control can move to a `catch`. A loop may fail on a later pass, after what its body has written.
func MayThrow(node *ast.Node) bool {
	return ast.IsCallExpression(node) ||
		ast.IsNewExpression(node) ||
		ast.IsTaggedTemplateExpression(node) ||
		ast.IsAwaitExpression(node) ||
		ast.IsYieldExpression(node) ||
		ast.IsThrowStatement(node) ||
		coresyntaxast.IsLoopStatement(node)
}

func isInTry(node *ast.Node) bool {
	for outer := node; outer != nil; outer = tsx.Parent(outer) {
		if ast.IsFunctionLike(outer) {
			return false
		}
		if ast.IsTryStatement(outer) {
			return true
		}
	}
	return false
}

// These values require no binding lookup, which can throw for an uninitialized or missing name.
func isInertValue(node *ast.Node) bool {
	value := unwrapped(node)
	if ast.IsArrayLiteralExpression(value) {
		for _, element := range value.Elements() {
			if !isInertValue(element) {
				return false
			}
		}
		return true
	}
	return ast.IsLiteralExpression(value) ||
		ast.IsArrowFunction(value) ||
		ast.IsFunctionExpression(value) ||
		ast.IsOmittedExpression(value) ||
		value.Kind == ast.KindTrueKeyword ||
		value.Kind == ast.KindFalseKeyword ||
		value.Kind == ast.KindNullKeyword
}

// An inert value, or the built-in `Promise.resolve` or `reject` of one.
func surelyEvaluates(operand *ast.Node, typeChecker *checker.Checker) bool {
	value := unwrapped(operand)
	if !ast.IsCallExpression(value) {
		return isInertValue(value)
	}
	if !coreresource2.IsPromiseConstructorCall(value, map[string]bool{"reject": true, "resolve": true}, typeChecker) {
		return false
	}
	for _, argument := range tsx.Arguments(value) {
		if !isInertValue(argument) {
			return false
		}
	}
	return true
}

// `allSettled` waits for everything it lists even when one rejects, so only an operand that throws before the call is
// made can leave while `value` is still suspended. Any operand not known to evaluate may be that one.
// This assumes standard promise machinery: a listed promise whose `constructor` lookup throws rejects the whole call
// early, and a listed value before the invocation is not checked for that.
func waitsForListed(aggregation *ast.Node, value *ast.Node, typeChecker *checker.Checker) bool {
	callee := unwrapped(aggregation.Expression())
	list := tsx.Parent(value)
	if !coreresource.IsAccess(callee) {
		return false
	}
	if name, _ := coresyntaxast.StaticMemberName(callee); name != "allSettled" || !ast.IsArrayLiteralExpression(list) {
		return false
	}
	elements := list.Elements()
	later := []*ast.Node{}
	position := 0
	for index, element := range elements {
		if element == value || tsx.Unreparse(element) == value {
			position = index + 1
			break
		}
	}
	later = append(later, elements[position:]...)
	if arguments := tsx.Arguments(aggregation); len(arguments) > 1 {
		later = append(later, arguments[1:]...)
	}
	for _, operand := range later {
		if !surelyEvaluates(operand, typeChecker) {
			return false
		}
	}
	return true
}

// Where the caller has finished waiting for an invoked function, as in `await (async () => {})()` or
// `await Promise.all([(async () => {})()])`. A list can reject while the function is still suspended, so inside a `try`
// it counts only when it waits for everything. Outside one, a rejection leaves the caller before anything written after
// the `await` runs. The second result is false where the TS returns undefined.
func endOfAwait(callback *ast.Node, typeChecker *checker.Checker) (int, bool) {
	invocation := coresyntaxast.ImmediateInvocation(callback)
	if invocation == nil {
		return 0, false
	}
	value := coreresource2.OutermostWrapper(invocation)
	aggregation := aggregationListing(value, typeChecker)
	var waiting *ast.Node
	if aggregation != nil {
		waiting = tsx.Parent(coreresource2.OutermostWrapper(aggregation))
	} else {
		waiting = tsx.Parent(value)
	}
	if !ast.IsAwaitExpression(waiting) {
		return 0, false
	}
	if aggregation != nil && isInTry(waiting) && !waitsForListed(aggregation, value, typeChecker) {
		return 0, false
	}
	return waiting.End(), true
}

// The assignments a file makes to the binding `name` refers to.
func writesOf(name *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(name)
	writes := []*ast.Node{}
	for _, target := range assignedIdentifiers(ast.GetSourceFileOfNode(name), typeChecker).named(name.Text()) {
		if writtenSymbol(target, typeChecker) == symbol {
			writes = append(writes, target)
		}
	}
	return writes
}

// Whether `target` is written in a callback chained after `step`, which cannot run before `step` has.
func isWrittenFurtherAlong(target *ast.Node, step *ast.Node) bool {
	return tsx.FindAncestor(target, func(node *ast.Node) bool {
		receiving := coreresource2.CallReceivingCallback(node)
		if receiving == nil {
			return false
		}
		chained := expressionOf(receiving)
		return chained.Pos() <= step.Pos() && step.End() <= chained.End()
	}) != nil
}

// A later write in this reaction or its directly awaited successor cannot rebind the alias before this read.
func isReboundOnlyFurtherAlong(name *ast.Node, typeChecker *checker.Checker) bool {
	declaration := firstDeclaration(typeChecker.GetSymbolAtLocation(name))
	var declaringFunction *ast.Node
	if declaration != nil {
		declaringFunction = tsx.FindAncestor(declaration, ast.IsFunctionLike)
	}
	reaction := tsx.FindAncestor(name, ast.IsFunctionLike)
	var step *ast.Node
	if reaction != nil {
		step = coreresource2.PromiseStepOf(reaction, typeChecker)
	}
	if declaringFunction == nil || step == nil || tsx.FindAncestor(step, ast.IsFunctionLike) != declaringFunction {
		return false
	}
	for _, target := range writesOf(name, typeChecker) {
		owner := tsx.FindAncestor(target, ast.IsFunctionLike)
		if owner == declaringFunction {
			continue
		}
		if owner == reaction {
			if name.End() <= target.Pos() &&
				!sharesLoop(name, target) &&
				!sharesLoop(step, target) &&
				coreresource2.FinishesBeforeCallerContinues(reaction, typeChecker) {
				continue
			}
			return false
		}
		var later *ast.Node
		if owner != nil {
			later = coreresource2.PromiseStepOf(owner, typeChecker)
		}
		if later == nil || sharesLoop(step, target) || !ast.IsAwaitExpression(tsx.Parent(coreresource2.OutermostWrapper(later))) {
			return false
		}
		callee := unwrapped(later.Expression())
		if !(coreresource.IsAccess(callee) && unwrapped(callee.Expression()) == step) {
			return false
		}
	}
	return true
}

// A promise reaction never runs where it is registered. Even when the caller waits for it, whatever else that wait
// evaluates runs first, such as `(items = [], other)` listed beside it. Writes in the reaction itself are left to the
// walk, which reads them in order.
func isReboundBeforeReaction(node *ast.Node, name *ast.Node, typeChecker *checker.Checker) bool {
	reaction := tsx.FindAncestor(node, func(outer *ast.Node) bool {
		return coreresource2.PromiseStepOf(outer, typeChecker) != nil
	})
	var step *ast.Node
	if reaction != nil {
		step = coreresource2.PromiseStepOf(reaction, typeChecker)
	}
	if reaction == nil || step == nil {
		return false
	}
	wait := tsx.FindAncestor(step, func(outer *ast.Node) bool {
		return ast.IsAwaitExpression(outer) || ast.IsStatement(outer)
	})
	if wait == nil {
		return false
	}
	for _, target := range writesOf(name, typeChecker) {
		if wait.Pos() <= target.Pos() &&
			target.End() <= wait.End() &&
			!(reaction.Pos() <= target.Pos() && target.End() <= reaction.End()) &&
			!isWrittenFurtherAlong(target, step) {
			return true
		}
	}
	return false
}

// A direct, synchronous reset in the same statement list can replace the state before the setter reads it.
func isReboundByLocalReset(call *ast.Node, binding *ast.Node, writes []*ast.Node, typeChecker *checker.Checker) bool {
	if len(writes) != 1 {
		return false
	}
	target := writes[0]
	assignment := tsx.Parent(target)
	if !ast.IsBinaryExpression(assignment) ||
		tsx.Unreparse(assignment.AsBinaryExpression().Left) != target ||
		assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	value := unwrapped(assignment.AsBinaryExpression().Right)
	if !ast.IsArrayLiteralExpression(value) && !ast.IsObjectLiteralExpression(value) {
		return false
	}
	statement := tsx.Parent(coreresource2.OutermostWrapper(assignment))
	if !ast.IsExpressionStatement(statement) || !ast.IsBlock(tsx.Parent(statement)) || len(tsx.Statements(tsx.Parent(statement))) != 1 {
		return false
	}
	reset := tsx.Parent(tsx.Parent(statement))
	if !ast.IsFunctionDeclaration(reset) || reset.Name() == nil || reset.AsFunctionDeclaration().AsteriskToken != nil {
		return false
	}
	// Even an async reset runs synchronously up to its first await, which may be inside the assigned literal.
	if coresyntaxast.IsAsyncFunction(reset) {
		suspended := false
		relmisc.WalkNodes(value, func(node *ast.Node) bool {
			suspended = ast.IsAwaitExpression(node)
			return suspended
		}, ast.IsFunctionLike)
		if suspended {
			return false
		}
	}
	if !isStableBinding(reset.Name(), typeChecker) {
		return false
	}
	setter := tsx.Parent(coreresource2.OutermostWrapper(call))
	if !ast.IsExpressionStatement(setter) || !ast.IsBlock(tsx.Parent(setter)) {
		return false
	}
	initialization := tsx.FindAncestor(binding, ast.IsVariableDeclaration)
	// A hoisted var can be reset before its declaration runs and installs the original state.
	initializesBeforeSetter := initialization != nil &&
		initialization.Initializer() != nil &&
		initialization.Parent.Flags&ast.NodeFlagsBlockScoped == 0 &&
		initialization.End() <= setter.Pos() &&
		tsx.FindAncestor(initialization, ast.IsFunctionLike) == tsx.FindAncestor(setter, ast.IsFunctionLike)
	for _, invocation := range directCallsOf(reset, typeChecker) {
		invoking := tsx.Parent(coreresource2.OutermostWrapper(invocation))
		if ast.IsExpressionStatement(invoking) &&
			tsx.Parent(invoking) == tsx.Parent(setter) &&
			invoking.End() <= setter.Pos() &&
			(!initializesBeforeSetter || initialization.End() <= invoking.Pos()) {
			return true
		}
	}
	return false
}

// A callback that runs later, or an `async` invocation that has suspended, reads whatever the state binding holds by
// then. Unless every write is finished before the function starts, comes after the setter in the same run, or comes
// after the caller has awaited the function, that may not be the value that was changed.
func MayBeReboundBeforeRunning(call *ast.Node, state *ast.Node, typeChecker *checker.Checker) bool {
	declaration := firstDeclaration(typeChecker.GetSymbolAtLocation(state))
	if declaration == nil {
		return false
	}
	writes := writesOf(state, typeChecker)
	if len(writes) == 0 {
		return false
	}
	if isReboundByLocalReset(call, declaration, writes, typeChecker) {
		return true
	}
	if isReboundBeforeReaction(call, state, typeChecker) {
		return true
	}
	var deferred *ast.Node
	for node := call; node != nil; node = tsx.Parent(node) {
		// Callbacks around the declaration, such as a component passed to `memo`, do not capture it.
		if node.Pos() <= declaration.Pos() && declaration.End() <= node.End() {
			break
		}
		var matches bool
		if coreresource2.IsCallbackArgument(node) {
			matches = !coreresource2.FinishesBeforeCallerContinues(node, typeChecker)
		} else {
			matches = coreresource2.IsAsync(node) && coresyntaxast.ImmediateInvocation(node) != nil && followsSuspension(call, node)
		}
		if matches {
			deferred = node
			break
		}
	}
	if deferred == nil {
		return false
	}
	registering := tsx.FindAncestor(tsx.Parent(deferred), ast.IsFunctionLike)
	finished := math.Inf(1)
	if end, found := endOfAwait(deferred, typeChecker); found {
		finished = float64(end)
	}
	for _, target := range writes {
		if !isWrittenAfter(call, target) &&
			((target.End() > deferred.Pos() && float64(target.Pos()) < finished) ||
				tsx.FindAncestor(target, ast.IsFunctionLike) != registering ||
				sharesLoop(target, deferred)) {
			return true
		}
	}
	return false
}

// StateSetterCalledBy returns nil for undefined.
func StateSetterCalledBy(call *ast.Node, typeChecker *checker.Checker) *StateSetter {
	callee := coresyntaxast.WithoutParentheses(expressionOf(call))
	if !ast.IsIdentifier(callee) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(callee)
	// The symbol's declaration is the binding element; the useState call hangs off the declaration two levels up.
	var declaration *ast.Node
	if first := firstDeclaration(symbol); first != nil && first.Parent != nil {
		declaration = first.Parent.Parent
	}
	if declaration == nil {
		return nil
	}
	setter := stateSetterOf(declaration, typeChecker)
	if setter == nil || setter.SetterSymbol != symbol {
		return nil
	}
	if keepsSetter(declaration, call, callee, typeChecker) {
		return setter
	}
	return nil
}
