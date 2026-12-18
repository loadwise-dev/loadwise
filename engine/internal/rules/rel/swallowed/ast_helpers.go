package swallowed

import "github.com/microsoft/typescript-go/internal/ast"

// TODO(shared): mirrors lib/shared/analysis/ast-helpers.ts; move to its helper unit.

// enclosingFunction mirrors enclosingFunction: the nearest function-like ancestor.
func enclosingFunction(node *ast.Node) *ast.Node {
	return ast.FindAncestor(parentOf(node), ast.IsFunctionLike)
}
