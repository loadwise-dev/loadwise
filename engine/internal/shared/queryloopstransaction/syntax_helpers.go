// Helpers shared by the files of this package. They have no TypeScript file of their own: each one names the
// TypeScript expression it stands for.
package queryloopstransaction

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// is reports whether the node exists and has the kind: `ts.isX(node)` for a node that may be undefined.
func is(node *ast.Node, kind ast.Kind) bool {
	return node != nil && node.Kind == kind
}

// skipOuterExpressions is `ts.skipOuterExpressions(node)`.
func skipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// parentOf is `node.parent`: without the casts typescript-go synthesizes from JSDoc.
func parentOf(node *ast.Node) *ast.Node {
	return tsx.Parent(node)
}

// expressionOf is `node.expression` of the TypeScript tree.
func expressionOf(node *ast.Node) *ast.Node {
	return tsx.Unreparse(node.Expression())
}

// argumentsOf is `call.arguments` of the TypeScript tree; empty for `new X` without an argument list.
func argumentsOf(call *ast.Node) []*ast.Node {
	arguments := tsx.Arguments(call)
	unwrapped := make([]*ast.Node, len(arguments))
	for index, argument := range arguments {
		unwrapped[index] = tsx.Unreparse(argument)
	}
	return unwrapped
}

// sourceFileOf is `node.getSourceFile()`.
func sourceFileOf(node *ast.Node) *ast.SourceFile {
	return ast.GetSourceFileOfNode(node)
}

// nodeText is `node.getText()`.
func nodeText(node *ast.Node) string {
	return tsx.Text(sourceFileOf(node), node)
}

// nodeStart is `node.getStart()`.
func nodeStart(node *ast.Node) int {
	return tsx.Start(sourceFileOf(node), node)
}

// isConstDeclarationList is `declaration.parent.flags & ts.NodeFlags.Const` for a variable declaration.
func isConstDeclarationList(declaration *ast.Node) bool {
	return declaration.Parent.Flags&ast.NodeFlagsConst != 0
}
