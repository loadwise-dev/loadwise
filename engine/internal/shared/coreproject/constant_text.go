// Port of lib/security/constant-text.ts.
package coreproject

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ConstantText is constantText: a string literal, or the string literal initializer of the `const` an identifier
// names. Nil stands for undefined; expression may be nil.
func ConstantText(expression *ast.Node, typeChecker *checker.Checker) *string {
	if expression == nil {
		return nil
	}
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsStringLiteralLike(value) {
		text := value.Text()
		return &text
	}
	if !ast.IsIdentifier(value) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(value)
	target := symbol
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		target = typeChecker.GetAliasedSymbol(symbol)
	}
	var declaration *ast.Node
	if target != nil {
		declaration = target.ValueDeclaration
	}
	if declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		declaration.Parent.Flags&ast.NodeFlagsConst == 0 ||
		declaration.Initializer() == nil {
		return nil
	}
	initializer := sharedmisc.UnwrapExpression(declaration.Initializer())
	if ast.IsStringLiteralLike(initializer) {
		text := initializer.Text()
		return &text
	}
	return nil
}

// MemberKeyText is memberKeyText: the member name of `object.name`, `object['name']` or `object[NAME]`. Nil stands
// for undefined.
func MemberKeyText(access *ast.Node, typeChecker *checker.Checker) *string {
	name, known := coresyntaxast.StaticMemberName(access)
	if known {
		return &name
	}
	if !ast.IsElementAccessExpression(access) {
		return nil
	}
	return ConstantText(tsx.Unreparse(access.AsElementAccessExpression().ArgumentExpression), typeChecker)
}
