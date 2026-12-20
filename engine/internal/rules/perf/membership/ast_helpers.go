package membership

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// isMemberCall is isMemberCall of lib/shared/analysis/ast-helpers.ts.
func isMemberCall(node *ast.Node) bool {
	return node.Kind == ast.KindCallExpression && node.Expression().Kind == ast.KindPropertyAccessExpression
}

// enclosingFunction is enclosingFunction of ast-helpers.ts: the nearest function-like ancestor, crossing class
// boundaries; never the node itself.
func enclosingFunction(node *ast.Node) *ast.Node {
	return tsx.FindAncestor(node.Parent, ast.IsFunctionLike)
}

// valueDeclarationAt is `checker.getSymbolAtLocation(node)?.valueDeclaration`.
func valueDeclarationAt(context *rule.Context, node *ast.Node) *ast.Node {
	if symbol := context.Checker.GetSymbolAtLocation(node); symbol != nil {
		return symbol.ValueDeclaration
	}
	return nil
}
