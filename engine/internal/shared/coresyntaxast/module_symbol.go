package coresyntaxast

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// ModuleSymbolAtLocation is TypeScript's `checker.getSymbolAtLocation(specifier)` for a module specifier. TypeScript
// resolves the module of any `require('…')` string in a JavaScript file; the Go checker only does so when the call
// initializes a variable, so `require('./url-utils').default` resolves here explicitly.
func ModuleSymbolAtLocation(specifier *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	if specifier != nil && ast.IsStringLiteralLike(specifier) && ast.IsInJSFile(specifier) &&
		specifier.Parent != nil && ast.IsRequireCall(specifier.Parent, false) {
		return typeChecker.ResolveExternalModuleName(specifier)
	}
	return typeChecker.GetSymbolAtLocation(specifier)
}
