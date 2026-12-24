package corejsonreact

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

const stringRenderer = "preact-render-to-string"

// How far a factory may be re-exported before the module that renders it.
const factoryAliasDepth = 3

// A namespaced classic factory such as `App.h` that leads to a module which
// renders to strings produces markup that is never reconciled.
func usesStringRenderedFactory(context *rule.Context) bool {
	if context.Program == nil || context.Program.Options == nil || context.Checker == nil {
		return false
	}
	options := context.Program.Options
	root, member, dotted := strings.Cut(options.JsxFactory, ".")
	if options.Jsx != core.JsxEmitReact || !dotted || root == "React" || isClientComponent(context.File) ||
		ast.GetPragmaFromSourceFile(context.File, "jsx") != nil {
		return false
	}
	if _, keyed := rendererImports(context.File); keyed {
		return false
	}
	namespace := context.Checker.ResolveName(root, context.File.AsNode(), ast.SymbolFlagsValue|ast.SymbolFlagsAlias, false)
	if namespace == nil {
		return false
	}
	factory := context.Checker.GetPropertyOfType(context.Checker.GetTypeOfSymbol(namespace), member)
	return reachesStringRenderer(factory, context.Checker, factoryAliasDepth)
}

func reachesStringRenderer(symbol *ast.Symbol, typeChecker *checker.Checker, depth int) bool {
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if depth == 0 || symbol == nil || len(symbol.Declarations) != 1 {
		return false
	}
	declaration := symbol.Declarations[0]
	imports := ast.GetSourceFileOfNode(declaration).Imports()
	if slices.ContainsFunc(imports, func(module *ast.Node) bool { return module.Text() == stringRenderer }) {
		return true
	}
	if !ast.IsPropertyDeclaration(declaration) && !ast.IsPropertyAssignment(declaration) && !ast.IsVariableDeclaration(declaration) {
		return false
	}
	value := declaration.Initializer()
	if value == nil || !ast.IsPropertyAccessExpression(value) {
		return false
	}
	return reachesStringRenderer(typeChecker.GetSymbolAtLocation(value.Name()), typeChecker, depth-1)
}
