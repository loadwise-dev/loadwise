package coreautofocus

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Focus often moves only after the page was drawn again: `nextTick(() => input.value.focus())`. What the postponed
// function does is what the click does.

var postponingCalls = map[string]bool{
	"nextTick": true, "$nextTick": true, "tick": true, "setTimeout": true, "requestAnimationFrame": true, "queueMicrotask": true,
}

// What the postponing functions may be called on. Of these only `$nextTick` belongs to the component.
var postponingOwners = map[string]bool{"": true, "this": true, "Vue": true, "window": true}

// The packages that export one of them. A project can call its own function `tick`.
var postponingModules = map[string]bool{"vue": true, "vue-demi": true, "svelte": true, "@vue/composition-api": true, "@vue/runtime-core": true, "@vue/runtime-dom": true, "#imports": true}

func (reader *focusReader) postpones(call *ast.Node) bool {
	if !ast.IsCallExpression(call) || !postponingCalls[calledName(call)] {
		return false
	}
	name, owner := calledName(call), referencePath(calledOn(call))
	if !postponingOwners[owner] || owner == "" && calledOn(call) != nil || owner == "this" && name != "$nextTick" {
		return false
	}
	if owner != "" {
		return true
	}
	imported, isImported := reader.code.imports[name]
	if isImported {
		return postponingModules[imported.module]
	}
	// A function of the component under the same name does something of its own.
	return len(reader.code.variables[name]) == 0 && len(reader.code.members[name]) == 0 && !reader.isLocal(name)
}

// postponedOnlyFocuses reads the function that is run later, and `await nextTick()`, which runs none.
func (reader *focusReader) postponedOnlyFocuses(call *ast.Node) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return true
	}
	if slices.ContainsFunc(arguments[1:], func(argument *ast.Node) bool { return !onlyReads(argument) }) {
		return false
	}
	postponed := bareExpression(arguments[0])
	// A function written in place still uses the names around it.
	if ast.IsFunctionExpressionOrArrowFunction(postponed) && len(postponed.Parameters()) == 0 {
		if body := postponed.Body(); ast.IsBlock(body) {
			return reader.statementOnlyFocuses(body)
		}
		return reader.expressionOnlyFocuses(postponed.Body())
	}
	function := reader.namedFunction(postponed)
	return function != nil && reader.functionOnlyFocuses(function)
}

// onlyAsks is onlyReads for a condition that may leave the question to functions of the file: `if (mayTakeFocus())`.
func (reader *focusReader) onlyAsks(condition *ast.Node) bool {
	if onlyReads(condition) {
		return true
	}
	condition = bareExpression(condition)
	switch {
	case ast.IsBinaryExpression(condition) && isShortCircuit(condition):
		return reader.onlyAsks(condition.AsBinaryExpression().Left) && reader.onlyAsks(condition.AsBinaryExpression().Right)
	case isNegation(condition):
		return reader.onlyAsks(condition.AsPrefixUnaryExpression().Operand)
	case ast.IsCallExpression(condition):
		function := reader.namedFunction(bareExpression(condition.Expression()))
		return function != nil && function.Body() != nil && onlyReads(function.Body()) &&
			!slices.ContainsFunc(tsx.Arguments(condition), func(argument *ast.Node) bool { return !onlyReads(argument) })
	}
	return false
}
