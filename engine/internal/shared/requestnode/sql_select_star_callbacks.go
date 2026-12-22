// Port of lib/performance/request/sql-select-star-callbacks.ts.
// How a Kysely `$if`/`$call` callback changes the column projection of the query builder it is handed.
// Builder methods are immutable, so only the builder the callback returns decides the projection: one
// that continues the builder it was given keeps the earlier `selectAll()`, while one that clears the
// projection or builds a chain elsewhere replaces it. Unreadable callbacks and control flow may also
// replace it, so the wildcard is reported only when the callback provably keeps the projection.
package requestnode

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// `clearSelect` empties the projection; `$if`/`$call` hand the builder on to another callback.
const clearingStep = "clearSelect"

func isCallbackStep(name string) bool {
	return name == "$if" || name == "$call"
}

// localInitializer: the initializer of a local `const` binding, so a named callback or a builder alias is read like
// the inline form. A mutable binding may have been reassigned, so it is not evidence of the value used. Nil where
// TypeScript returns undefined.
func localInitializer(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	for _, declaration := range perfanalysis.SymbolDeclarations(identifier, typeChecker) {
		list := tsx.Parent(declaration)
		if ast.IsVariableDeclaration(declaration) &&
			declaration.Initializer() != nil &&
			ast.IsVariableDeclarationList(list) &&
			coresyntaxast.HasBitFlag(list.Flags, ast.NodeFlagsConst) &&
			ast.GetSourceFileOfNode(declaration) == ast.GetSourceFileOfNode(identifier) {
			return skipOuterExpressions(declaration.Initializer())
		}
	}
	return nil
}

func isCallback(node *ast.Node) bool {
	return ast.IsArrowFunction(node) || ast.IsFunctionExpression(node)
}

// inlineCallback returns an ArrowFunction or FunctionExpression, or nil.
func inlineCallback(argument *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if argument == nil {
		return nil
	}
	value := skipOuterExpressions(argument)
	if isCallback(value) {
		return value
	}
	if !ast.IsIdentifier(value) {
		return nil
	}
	initializer := localInitializer(value, typeChecker)
	if initializer != nil && isCallback(initializer) {
		return initializer
	}
	return nil
}

// callbackArgument: the callback a `$if`/`$call` step runs is its last argument.
func callbackArgument(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return inlineCallback(nil, typeChecker)
	}
	return inlineCallback(tsx.Unreparse(arguments[len(arguments)-1]), typeChecker)
}

// certainReturn: the callback's own return expression. Returns inside another function belong to that function, and a
// branch or a bare return leaves the builder value uncertain. Nil where TypeScript returns undefined.
func certainReturn(callback *ast.Node) *ast.Node {
	body := callback.Body()
	if !ast.IsBlock(body) {
		return body
	}
	statements := map[*ast.Node]bool{}
	for _, statement := range tsx.Statements(body) {
		statements[statement] = true
	}
	var returns []*ast.Node
	bare := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) {
			return
		}
		if ast.IsReturnStatement(node) {
			if node.Expression() != nil {
				returns = append(returns, node.Expression())
			} else {
				bare = true
			}
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	if bare || len(returns) != 1 || !statements[tsx.Parent(returns[0])] {
		return nil
	}
	return returns[0]
}

// writesParameter: a callback that writes its parameter hands on a builder the projection of which cannot be followed.
func writesParameter(callback *ast.Node, typeChecker *checker.Checker) bool {
	parameters := tsx.Parameters(callback)
	if len(parameters) == 0 || !ast.IsIdentifier(parameters[0].Name()) {
		return true
	}
	for _, use := range BindingUses(parameters[0], typeChecker) {
		if ast.IsAssignmentTarget(use) || ast.IsDeleteExpression(tsx.Parent(use)) {
			return true
		}
	}
	return false
}

// continuesParameter: whether the returned builder continues the parameter, and whether that chain clears the
// projection. A local alias is followed, so a builder stored before the return still counts.
func continuesParameter(expression *ast.Node, parameter *ast.Node, typeChecker *checker.Checker, visited map[*ast.Node]bool) bool {
	if parameter == nil || !ast.IsIdentifier(parameter.Name()) {
		return false
	}
	name := parameter.Name().Text()
	clears := false
	current := skipOuterExpressions(expression)
	for {
		if ast.IsIdentifier(current) {
			if current.Text() == name {
				return !clears
			}
			if visited[current] {
				return false
			}
			visited[current] = true
			initializer := localInitializer(current, typeChecker)
			if initializer == nil {
				return false
			}
			current = initializer
			continue
		}
		if ast.IsCallExpression(current) {
			access, ok := coresyntaxast.MemberAccess(skipOuterExpressions(current.Expression()))
			if !ok {
				return false
			}
			if access.Name == clearingStep {
				clears = true
			} else if isCallbackStep(access.Name) && CallbackClearsOrReplacesProjection(current, typeChecker, visited) {
				clears = true
			}
			current = skipOuterExpressions(access.Receiver)
			continue
		}
		if ast.IsPropertyAccessExpression(current) || ast.IsElementAccessExpression(current) {
			current = skipOuterExpressions(current.Expression())
			continue
		}
		if ast.IsAwaitExpression(current) {
			current = skipOuterExpressions(current.Expression())
			continue
		}
		return false
	}
}

// CallbackClearsOrReplacesProjection is callbackClearsOrReplacesProjection: true when a `$if`/`$call` step no longer
// provably continues with the builder it was given. `$if` only runs its callback when the condition holds, so an
// unproven condition leaves the wildcard in place. visited is nil for the TS default of a new Set.
func CallbackClearsOrReplacesProjection(call *ast.Node, typeChecker *checker.Checker, visited map[*ast.Node]bool) bool {
	if visited == nil {
		visited = map[*ast.Node]bool{}
	}
	access, ok := coresyntaxast.MemberAccess(skipOuterExpressions(call.Expression()))
	if !ok || !isCallbackStep(access.Name) {
		return false
	}
	if visited[call] {
		return true
	}
	visited[call] = true
	if access.Name == "$if" {
		var condition *ast.Node
		if argument := astkit.Argument(call, 0); argument != nil {
			condition = skipOuterExpressions(argument)
		}
		if condition == nil || condition.Kind != ast.KindTrueKeyword {
			return false
		}
	}
	callback := callbackArgument(call, typeChecker)
	if callback == nil || writesParameter(callback, typeChecker) {
		return true
	}
	returned := certainReturn(callback)
	if returned == nil {
		return true
	}
	var parameter *ast.Node
	if parameters := tsx.Parameters(callback); len(parameters) > 0 {
		parameter = parameters[0]
	}
	return !continuesParameter(returned, parameter, typeChecker, visited)
}
