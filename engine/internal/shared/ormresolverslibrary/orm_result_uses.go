package ormresolverslibrary

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func isLogicalOperator(kind ast.Kind) bool {
	return kind == ast.KindAmpersandAmpersandToken || kind == ast.KindBarBarToken
}

func isNullish(expression *ast.Node) bool {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	return value.Kind == ast.KindNullKeyword || (ast.IsIdentifier(value) && value.Text() == "undefined")
}

// The value a truthiness test reads: `x`, `!x`, `!!x`, `Boolean(x)`, `x != null`, `x !== null` or
// `x !== undefined`. nil when the TS returns undefined.
func testedValue(expression *ast.Node, allowBare bool, typeChecker *checker.Checker) *ast.Node {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if ast.IsPrefixUnaryExpression(value) && value.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		value = ast.SkipOuterExpressions(value.AsPrefixUnaryExpression().Operand, ast.OEKAll)
		if ast.IsPrefixUnaryExpression(value) && value.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
			value = ast.SkipOuterExpressions(value.AsPrefixUnaryExpression().Operand, ast.OEKAll)
		}
		return value
	}
	if ast.IsCallExpression(value) && len(tsx.Arguments(value)) == 1 &&
		coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(value.Expression()), "Boolean", typeChecker) {
		return ast.SkipOuterExpressions(tsx.Arguments(value)[0], ast.OEKAll)
	}
	if ast.IsBinaryExpression(value) {
		binary := value.AsBinaryExpression()
		if (binary.OperatorToken.Kind == ast.KindExclamationEqualsToken &&
			ast.SkipOuterExpressions(binary.Right, ast.OEKAll).Kind == ast.KindNullKeyword) ||
			(binary.OperatorToken.Kind == ast.KindExclamationEqualsEqualsToken && isNullish(binary.Right)) {
			return ast.SkipOuterExpressions(binary.Left, ast.OEKAll)
		}
	}
	if allowBare {
		return value
	}
	return nil
}

func usedOnlyInNextCondition(declaration *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) ||
		tsx.DeclaredType(declaration) != nil || !coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return false
	}
	statement := declaration.Parent.Parent
	block := statement.Parent
	if !ast.IsVariableStatement(statement) || !ast.IsBlock(block) {
		return false
	}
	var guard *ast.Node
	statements := block.Statements()
	for index, candidate := range statements {
		if candidate == statement {
			// `block.statements[indexOf + 1]`: undefined past the end.
			if index+1 < len(statements) {
				guard = statements[index+1]
			}
			break
		}
	}
	if guard == nil || (!ast.IsIfStatement(guard) && !ast.IsReturnStatement(guard)) || guard.Expression() == nil {
		return false
	}
	// `return row` hands the entity on; only a boolean form of it is an existence test.
	condition := testedValue(guard.Expression(), ast.IsIfStatement(guard), typeChecker)
	if condition == nil || !ast.IsIdentifier(condition) || condition.Text() != declaration.Name().Text() {
		return false
	}
	return queryloopsquery.SingleUseInBlock(block, condition.Text())
}

// ExistenceUse reads how a result is used to test existence. call is a CallExpression, awaited an AwaitExpression (nil
// when undefined). The result is "exists", "existsBy", or "" for undefined.
func ExistenceUse(call *ast.Node, awaited *ast.Node, method string, typeChecker *checker.Checker) string {
	if awaited == nil || (method != "findOne" && method != "findOneBy") || len(tsx.Arguments(call)) != 1 {
		return ""
	}
	// Changing the method also changes the return type. Leave explicitly asserted
	// entities and Promise<Entity> values alone, even if their final use is boolean.
	operand := tsx.Unreparse(awaited.Expression())
	for ast.IsParenthesizedExpression(operand) {
		operand = tsx.Unreparse(operand.Expression())
	}
	if operand != call {
		return ""
	}
	options := ast.SkipOuterExpressions(tsx.Arguments(call)[0], ast.OEKAll)
	if !ast.IsObjectLiteralExpression(options) || len(options.Properties()) == 0 {
		return ""
	}
	if method == "findOne" {
		property := options.Properties()[0]
		if len(options.Properties()) != 1 || !ast.IsPropertyAssignment(property) ||
			ast.IsComputedPropertyName(property.Name()) || property.Name().Text() != "where" ||
			!ast.IsObjectLiteralExpression(ast.SkipOuterExpressions(property.Initializer(), ast.OEKAll)) {
			return ""
		}
	}
	value := awaited
	for ast.IsParenthesizedExpression(tsx.Parent(value)) {
		value = tsx.Parent(value)
	}
	for ast.IsBinaryExpression(tsx.Parent(value)) && isLogicalOperator(tsx.Parent(value).AsBinaryExpression().OperatorToken.Kind) {
		value = tsx.Parent(value)
		for ast.IsParenthesizedExpression(tsx.Parent(value)) {
			value = tsx.Parent(value)
		}
	}
	use := tsx.Parent(value)
	if usedOnlyInNextCondition(use, typeChecker) ||
		(ast.IsPrefixUnaryExpression(use) && use.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken) ||
		(ast.IsIfStatement(use) && use.Expression() == value) ||
		(ast.IsConditionalExpression(use) && use.AsConditionalExpression().Condition == value) {
		if method == "findOne" {
			return "exists"
		}
		return "existsBy"
	}
	return ""
}

// LengthRead finds a length read of the result. awaited is an AwaitExpression (nil when undefined); the result is a
// MemberName node, nil when undefined.
func LengthRead(awaited *ast.Node) *ast.Node {
	if awaited == nil {
		return nil
	}
	expression := sharedmisc.OutermostExpression(awaited)
	access := tsx.Parent(expression)
	if ast.IsVariableDeclaration(access) && tsx.Unreparse(access.Initializer()) == expression {
		return queryloopsquery.ReturnedLength(access)
	}
	if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != expression || access.Name().Text() != "length" {
		return nil
	}
	use := sharedmisc.OutermostExpression(access)
	if !ast.IsAssignmentTarget(access) && !ast.IsDeleteExpression(tsx.Parent(use)) && !queryloopsquery.IsDiscardedValue(use) {
		return access.Name()
	}
	return nil
}
