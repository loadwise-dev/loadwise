// Port of lib/performance/analysis/function-kinds.ts.
package coresyntaxast

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// HasFunctionBody is hasFunctionBody of function-kinds.ts.
func HasFunctionBody(node *ast.Node) bool {
	return ast.IsFunctionLike(node) && node.Body() != nil
}
