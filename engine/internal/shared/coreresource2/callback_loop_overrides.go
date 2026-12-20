// Port of lib/reliability/callback-loop-overrides.ts.
package coreresource2

import (
	"math"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// An argument write across loop passes only hides the builtin when its earlier callback has no effects. writes are
// BinaryExpression nodes; initial is nil where the TS passes undefined.
func argumentOverridePersists(statement *ast.Node, writes []*ast.Node, initial *ast.Node, checker *checker.Checker) bool {
	if statement.Kind != ast.KindExpressionStatement || !isKind(parentOf(statement), ast.KindBlock) {
		return false
	}
	call := sharedmisc.UnwrapExpression(statement.Expression())
	if !isKind(call, ast.KindCallExpression) {
		return false
	}
	body := parentOf(statement)
	loop := parentOf(body)
	if !isKind(loop, ast.KindForStatement) || loop.AsForStatement().Statement != body {
		return false
	}
	// An array literal evaluated inside this loop is new each pass, including one reached through own data fields.
	if initial != nil && initial.Kind == ast.KindArrayLiteralExpression && body.Pos() <= initial.Pos() && initial.End() <= body.End() {
		return false
	}
	if len(statementsOf(body)) != 1 {
		return false
	}
	initializer := loop.Initializer()
	if initializer == nil || initializer.Kind != ast.KindVariableDeclarationList || len(initializer.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return false
	}
	declaration := initializer.AsVariableDeclarationList().Declarations.Nodes[0]
	name := declaration.Name()
	start := tsx.Unreparse(declaration.Initializer())
	if name.Kind != ast.KindIdentifier || start == nil || start.Kind != ast.KindNumericLiteral {
		return false
	}
	counter := checker.GetSymbolAtLocation(name)
	if counter == nil {
		return false
	}
	limit, hasLimit := comparisonNumber(loop.AsForStatement().Condition, ast.KindLessThanToken, counter, checker)
	increment := tsx.Unreparse(loop.AsForStatement().Incrementor)
	if !hasLimit || increment == nil || increment.Kind != ast.KindPostfixUnaryExpression {
		return false
	}
	if increment.AsPostfixUnaryExpression().Operator != ast.KindPlusPlusToken ||
		checker.GetSymbolAtLocation(tsx.Unreparse(increment.AsPostfixUnaryExpression().Operand)) != counter {
		return false
	}
	arguments := argumentsOf(call)
	if len(arguments) != 2 {
		return false
	}
	callback := sharedmisc.UnwrapExpression(arguments[0])
	write := sharedmisc.UnwrapExpression(arguments[1])
	if callback.Kind != ast.KindArrowFunction || len(tsx.Parameters(callback)) != 0 || callback.Body().Kind != ast.KindBlock {
		return false
	}
	if write.Kind != ast.KindBinaryExpression || !slices.Contains(writes, write) {
		return false
	}
	override := sharedmisc.UnwrapExpression(tsx.Unreparse(write.AsBinaryExpression().Right))
	if override.Kind != ast.KindArrowFunction || len(tsx.Parameters(override)) != 0 || override.Body().Kind != ast.KindBlock {
		return false
	}
	if len(statementsOf(override.Body())) != 0 || len(statementsOf(callback.Body())) != 1 {
		return false
	}
	guard := statementsOf(callback.Body())[0]
	if guard.Kind != ast.KindIfStatement || guard.AsIfStatement().ElseStatement != nil {
		return false
	}
	first := numberOfLiteral(start.Text())
	guardedPass, hasGuardedPass := comparisonNumber(guard.Expression(), ast.KindEqualsEqualsEqualsToken, counter, checker)
	return first < limit && hasGuardedPass && guardedPass != first
}

// numberOfLiteral is Number(text) for the text of a numeric literal; NaN where JavaScript gives NaN.
func numberOfLiteral(text string) float64 {
	number, ok := jskit.ToNumber(text)
	if !ok {
		return math.NaN()
	}
	return number
}

// comparisonNumber returns the number a comparison of the symbol with a literal uses; ok is false where the TS returns
// undefined.
func comparisonNumber(expression *ast.Node, operator ast.Kind, symbol *ast.Symbol, checker *checker.Checker) (number float64, ok bool) {
	value := sharedmisc.UnwrapExpression(expression)
	if value == nil || value.Kind != ast.KindBinaryExpression || value.AsBinaryExpression().OperatorToken.Kind != operator {
		return 0, false
	}
	left := sharedmisc.UnwrapExpression(tsx.Unreparse(value.AsBinaryExpression().Left))
	right := sharedmisc.UnwrapExpression(tsx.Unreparse(value.AsBinaryExpression().Right))
	if left.Kind == ast.KindIdentifier && right.Kind == ast.KindNumericLiteral && checker.GetSymbolAtLocation(left) == symbol {
		return numberOfLiteral(right.Text()), true
	}
	return 0, false
}
