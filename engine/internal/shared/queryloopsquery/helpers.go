package queryloopsquery

// Go-side helpers shared by the files of this unit. They have no TypeScript file of their own: each one stands for a
// TypeScript API call or a single-use import that Go spells differently.

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// skipOuterExpressions is ts.skipOuterExpressions(node): parentheses, assertions, non-null operators and satisfies.
func skipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// parentOf is node.parent as TypeScript has it, without the casts typescript-go synthesizes in JavaScript files.
func parentOf(node *ast.Node) *ast.Node {
	return tsx.Parent(node)
}

// expressionOf is node.expression of a node that holds an expression slot.
func expressionOf(node *ast.Node) *ast.Node {
	return tsx.Unreparse(node.Expression())
}

// callArguments is call.arguments, each argument as TypeScript holds it.
func callArguments(call *ast.Node) []*ast.Node {
	arguments := tsx.Arguments(call)
	unwrapped := make([]*ast.Node, len(arguments))
	for index, argument := range arguments {
		unwrapped[index] = tsx.Unreparse(argument)
	}
	return unwrapped
}

// firstArgument is call.arguments[0]; nil where TypeScript yields undefined.
func firstArgument(call *ast.Node) *ast.Node {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	return tsx.Unreparse(arguments[0])
}

// sourceFileOf is node.getSourceFile().
func sourceFileOf(node *ast.Node) *ast.SourceFile {
	return ast.GetSourceFileOfNode(node)
}

// hasNodeFlag is `node.flags & flag` as a truth value.
func hasNodeFlag(node *ast.Node, flag ast.NodeFlags) bool {
	return node.Flags&flag != 0
}

// indexOfNode is array.indexOf(node) over a statement list; -1 when absent.
func indexOfNode(nodes []*ast.Node, node *ast.Node) int {
	for index, candidate := range nodes {
		if candidate == node {
			return index
		}
	}
	return -1
}

// nodeAt is array[index] of a statement list; nil where TypeScript yields undefined.
func nodeAt(nodes []*ast.Node, index int) *ast.Node {
	if index < 0 || index >= len(nodes) {
		return nil
	}
	return nodes[index]
}
