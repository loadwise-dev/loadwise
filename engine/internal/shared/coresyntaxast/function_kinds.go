// Port of lib/performance/analysis/function-kinds.ts.
package coresyntaxast

import (
	"github.com/microsoft/typescript-go/internal/ast"
)

// HasFunctionBody is hasFunctionBody of function-kinds.ts.
func HasFunctionBody(node *ast.Node) bool {
	return ast.IsFunctionLike(node) && node.Body() != nil
}
