package swallowed

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// TODO(shared): mirrors lib/shared/analysis/ast-const-references.ts; move to its helper unit.

// outermostExpression mirrors outermostExpression: the node, climbed through the parentheses, casts and non-null
// assertions around it.
func outermostExpression(node *ast.Node) *ast.Node {
	for {
		parent := node.Parent
		if parent == nil || !ast.IsOuterExpression(parent, ast.OEKAll) || parent.Expression() != node {
			return node
		}
		node = parent
	}
}

// isPropertyNamePosition mirrors isPropertyNamePosition: the identifier names a property here, not a variable.
func isPropertyNamePosition(node *ast.Node) bool {
	parent := parentOf(node)
	if parent == nil {
		return false
	}
	switch parent.Kind {
	case ast.KindPropertyAccessExpression:
		return parent.Name() == node
	case ast.KindQualifiedName:
		return parent.AsQualifiedName().Right == node
	case ast.KindBindingElement:
		return parent.AsBindingElement().PropertyName == node
	}
	return false
}

// symbolOf mirrors symbolOf.
func symbolOf(typeChecker *checker.Checker, identifier *ast.Node) *ast.Symbol {
	parent := parentOf(identifier)
	if parent != nil && parent.Kind == ast.KindShorthandPropertyAssignment && parent.Name() == identifier {
		return typeChecker.GetShorthandAssignmentValueSymbol(parent)
	}
	return typeChecker.GetSymbolAtLocation(identifier)
}

// referenceSymbol mirrors referenceSymbol.
func referenceSymbol(typeChecker *checker.Checker, reference *ast.Node) *ast.Symbol {
	specifier := parentOf(reference)
	if !isKind(specifier, ast.KindExportSpecifier) {
		return symbolOf(typeChecker, reference)
	}
	exportSpecifier := specifier.AsExportSpecifier()
	if exportSpecifier.PropertyName != nil && exportSpecifier.PropertyName != reference {
		return nil
	}
	statement := specifier.Parent.Parent
	if exportSpecifier.IsTypeOnly || statement.IsTypeOnly() || statement.ModuleSpecifier() != nil {
		return nil
	}
	exported := typeChecker.GetSymbolAtLocation(specifier.Name())
	if exported != nil && exported.Flags&ast.SymbolFlagsAlias != 0 {
		return typeChecker.GetAliasedSymbol(exported)
	}
	return exported
}
