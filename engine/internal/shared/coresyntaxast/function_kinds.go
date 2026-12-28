package coresyntaxast

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func HasFunctionBody(node *ast.Node) bool {
	return ast.IsFunctionLike(node) && node.Body() != nil
}
