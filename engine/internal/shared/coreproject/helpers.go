package coreproject

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// firstDeclaration is `symbol?.declarations?.[0]`.
func firstDeclaration(symbol *ast.Symbol) *ast.Node {
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	return symbol.Declarations[0]
}
