// Helpers of this package that adapt typescript-go's trees to the shape TypeScript gives the same file. They are not
// the port of a TypeScript file.
package coreresource2

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// parentOf is node.parent: without the casts typescript-go synthesizes from JSDoc.
func parentOf(node *ast.Node) *ast.Node {
	return tsx.Parent(node)
}

// expressionOf is node.expression of the TypeScript tree.
func expressionOf(node *ast.Node) *ast.Node {
	return tsx.Unreparse(node.Expression())
}

// argumentsOf is call.arguments of the TypeScript tree; empty for `new X` without an argument list.
func argumentsOf(call *ast.Node) []*ast.Node {
	arguments := tsx.Arguments(call)
	unwrapped := make([]*ast.Node, len(arguments))
	for index, argument := range arguments {
		unwrapped[index] = tsx.Unreparse(argument)
	}
	return unwrapped
}

// argumentAt is call.arguments[index]: nil out of range.
func argumentAt(call *ast.Node, index int) *ast.Node {
	return elementAt(argumentsOf(call), index)
}

// statementsOf is block.statements or sourceFile.statements.
func statementsOf(node *ast.Node) []*ast.Node {
	return tsx.Statements(node)
}

// sourceFileOf is node.getSourceFile().
func sourceFileOf(node *ast.Node) *ast.SourceFile {
	return ast.GetSourceFileOfNode(node)
}

// nodeText is node.getText().
func nodeText(node *ast.Node) string {
	return tsx.Text(sourceFileOf(node), node)
}

// nodeStart is node.getStart().
func nodeStart(node *ast.Node) int {
	return tsx.Start(sourceFileOf(node), node)
}

// elementAt is nodes[index] in JavaScript: out of range gives nil.
func elementAt(nodes []*ast.Node, index int) *ast.Node {
	if index < 0 || index >= len(nodes) {
		return nil
	}
	return nodes[index]
}

// lastNode is nodes.at(-1).
func lastNode(nodes []*ast.Node) *ast.Node {
	return elementAt(nodes, len(nodes)-1)
}

// indexOf is array.indexOf(node): -1 when absent.
func indexOf(nodes []*ast.Node, node *ast.Node) int {
	for index, candidate := range nodes {
		if candidate == node {
			return index
		}
	}
	return -1
}

func isKind(node *ast.Node, kind ast.Kind) bool {
	return node != nil && node.Kind == kind
}

// isFunctionExpressionLike is `ts.isArrowFunction(node) || ts.isFunctionExpression(node)`.
func isFunctionExpressionLike(node *ast.Node) bool {
	return node.Kind == ast.KindArrowFunction || node.Kind == ast.KindFunctionExpression
}

// isBlockOrSourceFile is `ts.isBlock(node) || ts.isSourceFile(node)`.
func isBlockOrSourceFile(node *ast.Node) bool {
	return node != nil && (node.Kind == ast.KindBlock || node.Kind == ast.KindSourceFile)
}

// lastName is names.at(-1) ?? ”.
func lastName(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return names[len(names)-1]
}
