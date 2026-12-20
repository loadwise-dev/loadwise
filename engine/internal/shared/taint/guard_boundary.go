// Port of lib/security/taint/guard-boundary.ts.
package taint

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// GuardBoundary is how far up from a use a guard of a stable binding can sit: the use's own function, or the function
// that declares the binding when only arrow functions and function expressions lie between them.
// Those are created where they appear, so after a guard that precedes them; a hoisted function
// declaration or a method can run before the guard.
func GuardBoundary(declaration *ast.Node, fn *ast.Node) *ast.Node {
	declaring := tsx.FindAncestor(declaration, ast.IsFunctionLike)
	boundary := fn
	for boundary != declaring && (ast.IsArrowFunction(boundary) || ast.IsFunctionExpression(boundary)) {
		outer := tsx.FindAncestor(tsx.Parent(boundary), ast.IsFunctionLike)
		if outer == nil {
			return fn
		}
		boundary = outer
	}
	if boundary == declaring {
		return boundary
	}
	return fn
}
