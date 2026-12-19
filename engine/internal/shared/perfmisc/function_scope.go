// Port of lib/performance/async/function-scope.ts.
package perfmisc

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsources"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// FunctionBody is the body of the enclosing function, or the source file when there is none (or it has no body).
func FunctionBody(node *ast.Node) *ast.Node {
	owner := coresyntaxast.EnclosingFunction(node)
	if owner != nil && requestsources.IsFunctionLikeDeclaration(owner) {
		if body := owner.Body(); body != nil {
			return body
		}
	}
	return ast.GetSourceFileOfNode(node).AsNode()
}

// ForEachInScope visits the scope and every descendant in preorder.
func ForEachInScope(scope *ast.Node, visit func(node *ast.Node)) {
	var walk func(node *ast.Node)
	walk = func(node *ast.Node) {
		visit(node)
		tsx.ForEachChild(node, walk)
	}
	walk(scope)
}
