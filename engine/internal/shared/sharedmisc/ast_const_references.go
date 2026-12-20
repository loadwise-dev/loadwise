// Port of lib/shared/analysis/ast-const-references.ts.
package sharedmisc

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const maxSingleUseDepth = 8

// UnwrapExpression strips parentheses, `as`, `satisfies`, `!` and `<T>x`. `await` stays: it changes the value. A nil
// expression returns nil.
func UnwrapExpression(expression *ast.Node) *ast.Node {
	if expression == nil {
		return nil
	}
	return ast.SkipOuterExpressions(expression, ast.OEKAll)
}

// OutermostExpression is the outermost outer expression (parentheses, `as`...) that wraps `expression`.
func OutermostExpression(expression *ast.Node) *ast.Node {
	for {
		// The casts typescript-go synthesizes from JSDoc sit between the real nodes: look through them.
		parent := tsx.Parent(expression)
		if parent == nil || !ast.IsOuterExpression(parent, ast.OEKAll) || tsx.Unreparse(parent.Expression()) != expression {
			return expression
		}
		expression = parent
	}
}

// IsPropertyNamePosition reports whether the identifier names a property here, not a variable, so it never refers to a
// global.
func IsPropertyNamePosition(node *ast.Node) bool {
	parent := tsx.Parent(node)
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

// SymbolOf is the symbol of an identifier; a shorthand property name resolves to its value symbol. Nil when unresolved.
func SymbolOf(identifier *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	parent := tsx.Parent(identifier)
	if parent != nil && parent.Kind == ast.KindShorthandPropertyAssignment && parent.Name() == identifier {
		return typeChecker.GetShorthandAssignmentValueSymbol(parent)
	}
	return typeChecker.GetSymbolAtLocation(identifier)
}

// ConstInitializer is the unwrapped initializer of the `const` the identifier refers to, or nil.
func ConstInitializer(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := SymbolOf(identifier, typeChecker)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	declaration := symbol.Declarations[0]
	if declaration != nil && declaration.Kind == ast.KindVariableDeclaration &&
		declaration.Parent.Flags&ast.NodeFlagsConst != 0 && declaration.Initializer() != nil {
		return UnwrapExpression(declaration.Initializer())
	}
	return nil
}

// IdentifiersByName lists the identifiers below `scope` by their text, in source order. Cache syntax only so a watch
// build that reuses the tree with a new checker sees current symbols.
// The TypeScript caches the map per scope node in a WeakMap. This function has no program to keep that cache in, so it
// walks the scope on every call; SingleUseConstValue, which holds the checker, caches per program.
func IdentifiersByName(scope *ast.Node) *jskit.Map[string, []*ast.Node] {
	byName := jskit.NewMap[string, []*ast.Node]()
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node.Kind == ast.KindIdentifier {
			sameName, _ := byName.Get(node.Text())
			byName.Set(node.Text(), append(sameName, node))
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return byName
}

var scopeIdentifiersKey = rule.NewKey[map[*ast.Node]*jskit.Map[string, []*ast.Node]]("sharedmisc.scope-identifiers")

// scopeIdentifiers is IdentifiersByName(scope) of the TypeScript, cached per scope node in the checker's program. A
// checker the engine does not track (a test) gets no cache, with the same result.
func scopeIdentifiers(typeChecker *checker.Checker, scope *ast.Node) *jskit.Map[string, []*ast.Node] {
	cache := scopeIdentifierCache(typeChecker)
	if cache == nil {
		return IdentifiersByName(scope)
	}
	if known, ok := cache[scope]; ok {
		return known
	}
	byName := IdentifiersByName(scope)
	cache[scope] = byName
	return byName
}

func scopeIdentifierCache(typeChecker *checker.Checker) (cache map[*ast.Node]*jskit.Map[string, []*ast.Node]) {
	defer func() {
		if recover() != nil {
			cache = nil
		}
	}()
	return scopeIdentifiersKey.InChecker(typeChecker, func() map[*ast.Node]*jskit.Map[string, []*ast.Node] {
		return map[*ast.Node]*jskit.Map[string, []*ast.Node]{}
	})
}

// IsTypeOnlyReference reports whether the reference sits in a type position.
func IsTypeOnlyReference(reference *ast.Node) bool {
	for node := tsx.Parent(reference); node != nil; node = tsx.Parent(node) {
		if node.Kind == ast.KindTypeQuery {
			return true
		}
		if node.Kind == ast.KindExpressionWithTypeArguments {
			// Instantiation expressions (`fn<T>`) and class `extends` clauses are runtime references.
			heritage := tsx.Parent(node)
			if heritage != nil && heritage.Kind == ast.KindHeritageClause &&
				(heritage.AsHeritageClause().Token == ast.KindImplementsKeyword || !ast.IsClassLike(tsx.Parent(heritage))) {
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

// ReferenceSymbol is the symbol a reference stands for; an export specifier resolves to the exported symbol.
func ReferenceSymbol(reference *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	specifier := tsx.Parent(reference)
	if specifier == nil || specifier.Kind != ast.KindExportSpecifier {
		return SymbolOf(reference, typeChecker)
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

// SingleUseConstValue follows a local const whose only use is this one. A local const object or array can still change
// through another reference or a module export. `seen` is the TS default parameter: nil starts an empty set.
func SingleUseConstValue(expression *ast.Node, typeChecker *checker.Checker, seen *jskit.Set[*ast.Node]) *ast.Node {
	if seen == nil {
		seen = jskit.NewSet[*ast.Node]()
	}
	value := UnwrapExpression(expression)
	if value.Kind != ast.KindIdentifier {
		return value
	}
	symbol := SymbolOf(value, typeChecker)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || declaration.Kind != ast.KindVariableDeclaration ||
		ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(value) ||
		seen.Has(declaration) || seen.Len() >= maxSingleUseDepth {
		return nil
	}
	initializer := ConstInitializer(value, typeChecker)
	if initializer == nil || ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0 {
		return nil
	}
	references, _ := scopeIdentifiers(typeChecker, ast.GetSourceFileOfNode(value).AsNode()).Get(value.Text())
	for _, reference := range references {
		if reference != value && reference != declaration.Name() && !IsTypeOnlyReference(reference) &&
			ReferenceSymbol(reference, typeChecker) == symbol {
			return nil
		}
	}
	seen.Add(declaration)
	return SingleUseConstValue(initializer, typeChecker, seen)
}
