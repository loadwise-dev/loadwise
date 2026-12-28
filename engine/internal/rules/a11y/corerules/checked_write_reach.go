package corerules

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// A write that waits for a click leaves the control without a state until then, so a script proves the state only when
// the write also runs without the visitor doing anything.

// runsUnasked is true when the node runs as the script starts, as the page loads, or in a function the script exports,
// with nothing on the way that may skip it.
func (reading *scriptReading) runsUnasked(node *ast.Node, visited map[*ast.Node]bool) bool {
	function, always := functionAlwaysRunning(node)
	if !always || function == nil {
		return always
	}
	if visited[function] {
		return false
	}
	visited[function] = true
	name, declaration := function.Name(), function
	if ast.IsVariableDeclaration(function.Parent) {
		name, declaration = function.Parent.Name(), function.Parent
	} else if !ast.IsFunctionDeclaration(function) {
		return reading.startedUnasked(outerParentheses(function), visited)
	}
	if name == nil || !ast.IsIdentifier(name) || reading.bindings[name.Text()] != 1 || reading.reassigned[name.Text()] {
		return false
	}
	return ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0 ||
		slices.ContainsFunc(reading.mentions[name.Text()], func(mention *ast.Node) bool {
			return mention != name && (mention.Parent.Kind == ast.KindExportSpecifier || reading.startedUnasked(mention, visited))
		})
}

// startedUnasked is true when the function is called, or handed to something that runs it, without waiting for an event.
func (reading *scriptReading) startedUnasked(function *ast.Node, visited map[*ast.Node]bool) bool {
	parent := function.Parent
	if !ast.IsCallExpression(parent) {
		return false
	}
	call := parent.AsCallExpression()
	return (call.Expression == function || runsGivenCallback(call, function) || scriptCalledName(call) == "each") && reading.runsUnasked(parent, visited)
}

func outerParentheses(node *ast.Node) *ast.Node {
	for ast.IsParenthesizedExpression(node.Parent) {
		node = node.Parent
	}
	return node
}

// functionAlwaysRunning is the function around the node, nil for the script itself; always is false when a run of it
// may pass the node by.
func functionAlwaysRunning(node *ast.Node) (function *ast.Node, always bool) {
	for ; node.Parent != nil; node = node.Parent {
		parent := node.Parent
		if ast.IsFunctionLike(parent) {
			return parent, parent.Body() == node
		}
		if !alwaysRunsPart(parent, node) {
			return nil, false
		}
	}
	return nil, true
}

func alwaysRunsPart(parent, part *ast.Node) bool {
	switch parent.Kind {
	case ast.KindBlock, ast.KindSourceFile:
		statements := parent.Statements()
		return !slices.ContainsFunc(statements[:max(slices.Index(statements, part), 0)], mayReturn)
	case ast.KindIfStatement:
		choice := parent.AsIfStatement()
		return part == choice.Expression || part == choice.ThenStatement && isFoundElement(choice.Expression)
	case ast.KindTryStatement, ast.KindExpressionStatement, ast.KindReturnStatement, ast.KindVariableStatement, ast.KindVariableDeclarationList,
		ast.KindVariableDeclaration, ast.KindParenthesizedExpression, ast.KindAwaitExpression, ast.KindVoidExpression,
		ast.KindPropertyAccessExpression, ast.KindCallExpression:
		return true
	}
	return false
}

// mayReturn passes over `if (!container) return`, since a page without the container has no element to write to.
func mayReturn(statement *ast.Node) bool {
	if ast.IsIfStatement(statement) {
		choice := statement.AsIfStatement()
		condition := unwrapped(choice.Expression)
		if choice.ElseStatement == nil && ast.IsPrefixUnaryExpression(condition) && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken &&
			isFoundElement(condition.AsPrefixUnaryExpression().Operand) {
			return false
		}
	}
	return returnsBefore(statement, statement.End())
}

func isFoundElement(expression *ast.Node) bool {
	expression = unwrapped(expression)
	return ast.IsIdentifier(expression) && heldElementID(expression) != ""
}

// heldElementID is the id by which the variable's element was looked up, read from the declaration in reach, because
// functions of one script often use one name for different elements.
func heldElementID(name *ast.Node) string {
	for scope := name.Parent; scope != nil; scope = scope.Parent {
		if ast.IsFunctionLike(scope) && slices.ContainsFunc(scope.Parameters(), func(parameter *ast.Node) bool { return declares(parameter, name.Text()) }) {
			return ""
		}
		if !ast.IsBlock(scope) && !ast.IsSourceFile(scope) {
			continue
		}
		if declaration := declarationIn(scope, name.Text()); declaration != nil {
			if reused(scope, name.Text()) {
				return ""
			}
			return lookedUpID(declaration.AsVariableDeclaration().Initializer)
		}
	}
	return ""
}

func declarationIn(scope *ast.Node, name string) *ast.Node {
	for _, statement := range scope.Statements() {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if declares(declaration, name) {
				return declaration
			}
		}
	}
	return nil
}
