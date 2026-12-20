package coreproject

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// firstDeclaration is `symbol?.declarations?.[0]`.
func firstDeclaration(symbol *ast.Symbol) *ast.Node {
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	return symbol.Declarations[0]
}

// valueDeclarationOf is `checker.getSymbolAtLocation(node)?.valueDeclaration`.
func valueDeclarationOf(typeChecker *checker.Checker, node *ast.Node) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil {
		return nil
	}
	return symbol.ValueDeclaration
}

// resolvedDeclaration is `checker.getResolvedSignature(call)?.declaration`.
func resolvedDeclaration(typeChecker *checker.Checker, call *ast.Node) *ast.Node {
	signature := typeChecker.GetResolvedSignature(call)
	if signature == nil {
		return nil
	}
	return signature.Declaration()
}
