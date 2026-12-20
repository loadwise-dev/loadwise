// Package callsyntax ports lib/performance/analysis/call-syntax.ts: small helpers for reading calls.
package callsyntax

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// SkipParentheses is skipParentheses of call-syntax.ts.
func SkipParentheses(node *ast.Node) *ast.Node {
	return tsx.SkipParentheses(node)
}

// CalleeName is calleeName(call, unwrap) of call-syntax.ts. A nil unwrap stands for the omitted argument, which
// steps over parentheses, assertions and non-null operators. The second result is false where TypeScript returns
// undefined.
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

// SkipOuterExpressions is ts.skipOuterExpressions(node) of call-syntax.ts: it steps over parentheses, assertions and
// non-null operators.
func SkipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}
