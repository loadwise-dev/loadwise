package membership

// TODO(H-perf-collections): shared with other ports of lib/shared/analysis/ast-const-references.ts.

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/callsyntax"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const maxSingleUseDepth = 8

// unwrapExpression is unwrapExpression: parentheses, `as`, `satisfies`, `!` and `<T>x`. `await` stays: it changes
// the value. A nil node stays nil, as the undefined overload does.
func unwrapExpression(expression *ast.Node) *ast.Node {
	if expression == nil {
		return nil
	}
	return callsyntax.SkipOuterExpressions(expression)
}

// outermostExpression is outermostExpression.
func outermostExpression(expression *ast.Node) *ast.Node {
	for ast.IsOuterExpression(expression.Parent, ast.OEKAll) && expression.Parent.Expression() == expression {
		expression = expression.Parent
	}
	return expression
}

// isPropertyNamePosition is isPropertyNamePosition: the identifier names a property here, not a variable, so it
// never refers to a global.
func isPropertyNamePosition(node *ast.Node) bool {
	parent := node.Parent
	return (parent.Kind == ast.KindPropertyAccessExpression && parent.Name() == node) ||
		(parent.Kind == ast.KindQualifiedName && parent.AsQualifiedName().Right == node) ||
		(parent.Kind == ast.KindBindingElement && parent.AsBindingElement().PropertyName == node)
}

// symbolOf is symbolOf.
func symbolOf(context *rule.Context, identifier *ast.Node) *ast.Symbol {
	parent := identifier.Parent
	if parent.Kind == ast.KindShorthandPropertyAssignment && parent.Name() == identifier {
		return context.Checker.GetShorthandAssignmentValueSymbol(parent)
	}
	return context.Checker.GetSymbolAtLocation(identifier)
}

// constInitializer is constInitializer.
func constInitializer(context *rule.Context, identifier *ast.Node) *ast.Node {
	symbol := symbolOf(context, identifier)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	declaration := symbol.Declarations[0]
	if declaration.Kind == ast.KindVariableDeclaration &&
		declaration.Parent.Flags&ast.NodeFlagsConst != 0 &&
		declaration.Initializer() != nil {
		return unwrapExpression(declaration.Initializer())
	}
	return nil
}

// scopeIdentifiers is the `scopeIdentifiers` WeakMap. It holds syntax only, keyed by source file.
var scopeIdentifiers = rule.NewKey[map[*ast.SourceFile]map[string][]*ast.Node]("membership.scope-identifiers")

// identifiersByName is identifiersByName, over a whole source file.
func identifiersByName(context *rule.Context, file *ast.SourceFile) map[string][]*ast.Node {
	byFile := scopeIdentifiers.InProgram(context.Program, func() map[*ast.SourceFile]map[string][]*ast.Node {
		return map[*ast.SourceFile]map[string][]*ast.Node{}
	})
	if known, ok := byFile[file]; ok {
		return known
	}
	byName := map[string][]*ast.Node{}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if node.Kind == ast.KindIdentifier {
			byName[node.Text()] = append(byName[node.Text()], node)
		}
	})
	byFile[file] = byName
	return byName
}

// isTypeOnlyReference is isTypeOnlyReference.
func isTypeOnlyReference(reference *ast.Node) bool {
	for node := reference.Parent; node != nil; node = node.Parent {
		if node.Kind == ast.KindTypeQuery {
			return true
		}
		if node.Kind == ast.KindExpressionWithTypeArguments {
			// Instantiation expressions (`fn<T>`) and class `extends` clauses are runtime references.
			if node.Parent.Kind == ast.KindHeritageClause &&
				(node.Parent.AsHeritageClause().Token == ast.KindImplementsKeyword || !ast.IsClassLike(node.Parent.Parent)) {
				return true
			}
			continue
		}
		if ast.IsTypeNode(node) {
			return true
		}
		if node.Kind == ast.KindBlock || node.Kind == ast.KindSourceFile {
			return false
		}
	}
	return false
}

// referenceSymbol is referenceSymbol.
func referenceSymbol(context *rule.Context, reference *ast.Node) *ast.Symbol {
	specifier := reference.Parent
	if specifier.Kind != ast.KindExportSpecifier {
		return symbolOf(context, reference)
	}
	if propertyName := specifier.AsExportSpecifier().PropertyName; propertyName != nil && propertyName != reference {
		return nil
	}
	statement := specifier.Parent.Parent
	if specifier.AsExportSpecifier().IsTypeOnly ||
		statement.AsExportDeclaration().IsTypeOnly ||
		statement.AsExportDeclaration().ModuleSpecifier != nil {
		return nil
	}
	exported := context.Checker.GetSymbolAtLocation(specifier.Name())
	if exported != nil && exported.Flags&ast.SymbolFlagsAlias != 0 {
		return context.Checker.GetAliasedSymbol(exported)
	}
	return exported
}

// singleUseConstValue is singleUseConstValue: a local const object or array can still change through another
// reference or a module export. seen is the `seen` Set; only membership and size are read.
func singleUseConstValue(context *rule.Context, expression *ast.Node, seen map[*ast.Node]bool) *ast.Node {
	value := unwrapExpression(expression)
	if value.Kind != ast.KindIdentifier {
		return value
	}
	symbol := symbolOf(context, value)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil ||
		declaration.Kind != ast.KindVariableDeclaration ||
		ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(value) ||
		seen[declaration] ||
		len(seen) >= maxSingleUseDepth {
		return nil
	}
	initializer := constInitializer(context, value)
	if initializer == nil || ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0 {
		return nil
	}
	for _, reference := range identifiersByName(context, ast.GetSourceFileOfNode(value))[value.Text()] {
		if reference != value &&
			reference != declaration.Name() &&
			!isTypeOnlyReference(reference) &&
			referenceSymbol(context, reference) == symbol {
			return nil
		}
	}
	seen[declaration] = true
	return singleUseConstValue(context, initializer, seen)
}
