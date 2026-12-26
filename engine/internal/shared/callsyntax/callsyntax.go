// Package callsyntax holds small helpers for reading calls.
package callsyntax

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// CalleeName returns the name a call invokes. A nil unwrap stands for the omitted argument, which steps over
// parentheses, assertions and non-null operators. The second result is false where there is no name.
func CalleeName(call *ast.Node, unwrap func(node *ast.Node) *ast.Node) (string, bool) {
	var callee *ast.Node
	if unwrap != nil {
		callee = unwrap(call.Expression())
	} else {
		callee = ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	}
	switch callee.Kind {
	case ast.KindIdentifier:
		return callee.Text(), true
	case ast.KindPropertyAccessExpression:
		return callee.Name().Text(), true
	}
	return "", false
}

// SkipOuterExpressions steps over parentheses, assertions and non-null operators.
func SkipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}
