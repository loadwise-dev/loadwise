package swallowed

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// TODO(shared): mirrors lib/shared/analysis/ast-semantics.ts; move to its helper unit.

// isUnshadowedGlobal mirrors isUnshadowedGlobal: a local `const process`, a parameter `window` or an import of the
// same name shadows the global. Lib globals and names the program never declares do not.
func isUnshadowedGlobal(typeChecker *checker.Checker, node *ast.Node, name string) bool {
	if !isIdentifierNamed(node, name) || isPropertyNamePosition(node) {
		return false
	}
	symbol := symbolOf(typeChecker, node)
	if symbol == nil {
		return true
	}
	for _, declaration := range symbol.Declarations {
		if !ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
			return false
		}
	}
	return true
}

// referencesOf mirrors referencesOf: every other identifier under the scope that resolves to the same symbol as the
// identifier, in source order.
func referencesOf(typeChecker *checker.Checker, identifier *ast.Node, scope *ast.Node) []*ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil {
		return nil
	}
	var references []*ast.Node
	walkNodes(scope, func(node *ast.Node) bool {
		if node.Kind == ast.KindIdentifier && node != identifier && node.Text() == identifier.Text() &&
			referenceSymbol(typeChecker, node) == symbol {
			references = append(references, node)
		}
		return false
	})
	return references
}
