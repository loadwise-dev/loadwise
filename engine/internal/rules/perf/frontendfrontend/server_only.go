package frontendfrontend

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const serverOnlyMessage = "This component only renders on the server, where nothing is remounted and there is no state to lose."

// serverOnlyReason needs positive proof that the outer component never runs in the browser: the `server-only`
// marker, an async component around the definition, or an async component rendered inside it. Client
// Components can be neither.
func serverOnlyReason(outer functionNode, context *rule.Context) string {
	file := context.File
	if sharedmisc.HasUseClientDirective(file) {
		return ""
	}
	importsMarker := slices.ContainsFunc(file.Imports(), func(module *ast.Node) bool { return module.Text() == "server-only" })
	if importsMarker || isInsideAsyncComponent(outer, context.Checker) || rendersAsyncComponent(outer, context.Checker) {
		return serverOnlyMessage
	}
	return ""
}

func isAsyncComponent(fn functionNode, typeChecker *checker.Checker) bool {
	return ast.HasSyntacticModifier(fn, ast.ModifierFlagsAsync) && returnsJsx(fn, typeChecker)
}

// A lowercase async function returning JSX may be a client helper, so only component names count.
func isInsideAsyncComponent(fn functionNode, typeChecker *checker.Checker) bool {
	for current := fn; current != nil; current = enclosingFunction(current) {
		if isComponent(current, typeChecker) && isAsyncComponent(current, typeChecker) {
			return true
		}
	}
	return false
}

func rendersAsyncComponent(outer functionNode, typeChecker *checker.Checker) bool {
	found := false
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsJsxOpeningElement(node) || ast.IsJsxSelfClosingElement(node) {
			found = isAsyncComponentTag(node.TagName(), typeChecker)
		}
		return found || node.ForEachChild(visit)
	}
	outer.ForEachChild(visit)
	return found
}

func isAsyncComponentTag(tag *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(tag) || !componentName.Test(tag.Text()) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(tag)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if ast.IsVariableDeclaration(declaration) {
		declaration = tsx.Unreparse(declaration.Initializer())
	}
	return declaration != nil && IsFunctionNode(declaration) && isAsyncComponent(declaration, typeChecker)
}
