// Port of lib/shared/analysis/stable-const-value.ts.
package maintanalysis

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const maxAliasDepth = 6

func isRead(reference *ast.Node) bool {
	parent := tsx.Parent(reference)
	return ast.IsSpreadAssignment(parent) || ast.IsSpreadElement(parent) || ast.IsTypeOfExpression(parent)
}

func isImmutableLiteral(expression *ast.Node, typeChecker *checker.Checker) bool {
	return ast.IsStringLiteralLike(expression) ||
		ast.IsNumericLiteral(expression) ||
		expression.Kind == ast.KindNullKeyword ||
		expression.Kind == ast.KindTrueKeyword ||
		expression.Kind == ast.KindFalseKeyword ||
		(ast.IsIdentifier(expression) && coresyntaxast.IsUnshadowedGlobal(expression, "undefined", typeChecker))
}

// StableConstValue returns nil where the TS returns undefined; isKnownRead may be nil.
func StableConstValue(argument *ast.Node, typeChecker *checker.Checker, isKnownRead func(reference *ast.Node) bool) *ast.Node {
	value := sharedmisc.UnwrapExpression(argument)
	for depth := 0; depth < maxAliasDepth && ast.IsIdentifier(value); depth++ {
		if value.Text() == "undefined" && coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker) {
			break
		}
		initializer := sharedmisc.ConstInitializer(value, typeChecker)
		var declaration *ast.Node
		if symbol := sharedmisc.SymbolOf(value, typeChecker); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		// The binding is constant, but other references or cross-file imports could change the object it holds.
		if initializer == nil ||
			declaration == nil ||
			!ast.IsVariableDeclaration(declaration) ||
			!ast.IsIdentifier(declaration.Name()) ||
			ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(value) ||
			(coresyntaxast.HasBitFlag(ast.GetCombinedModifierFlags(declaration), ast.ModifierFlagsExport) &&
				!isImmutableLiteral(initializer, typeChecker)) {
			return nil
		}
		for _, reference := range coresyntaxast.ReferencesOf(declaration.Name(), ast.GetSourceFileOfNode(value).AsNode(), typeChecker) {
			if reference != value && !isRead(reference) && !(isKnownRead != nil && isKnownRead(reference)) {
				return nil
			}
		}
		value = initializer
	}
	return value
}
