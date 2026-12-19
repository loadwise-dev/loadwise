// Port of lib/performance/request/request-input-bounds.ts.
package requestsql

import (
	"math"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

func isUpperBoundOperator(kind ast.Kind) bool {
	return kind == ast.KindGreaterThanToken || kind == ast.KindGreaterThanEqualsToken
}

func isLowerBoundOperator(kind ast.Kind) bool {
	return kind == ast.KindLessThanToken || kind == ast.KindLessThanEqualsToken
}

func terminatesBranch(statement *ast.Node) bool {
	if ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement) {
		return true
	}
	if !ast.IsBlock(statement) {
		return false
	}
	statements := tsx.Statements(statement)
	if len(statements) == 0 {
		return false
	}
	last := statements[len(statements)-1]
	return ast.IsReturnStatement(last) || ast.IsThrowStatement(last)
}

func hasTrpcLengthGuard(collection *ast.Node, handler *ast.Node, context *rule.Context) bool {
	binding := perfanalysis.ResolvedSymbol(collection, context.Checker)
	lengthOfCollection := func(node *ast.Node) bool {
		value := sharedmisc.UnwrapExpression(node)
		return ast.IsPropertyAccessExpression(value) && value.Name().Text() == "length" &&
			perfanalysis.ResolvedSymbol(value.Expression(), context.Checker) == binding
	}
	finiteLiteral := func(node *ast.Node) bool {
		value := sharedmisc.UnwrapExpression(node)
		if !ast.IsNumericLiteral(value) {
			return false
		}
		number, ok := jskit.ToNumber(value.Text())
		return ok && !math.IsInf(number, 0) && !math.IsNaN(number)
	}
	for current := collection; current != handler && tsx.Parent(current) != nil; current = tsx.Parent(current) {
		block := tsx.Parent(current)
		if ast.IsFunctionLike(block) {
			break
		}
		if !ast.IsBlock(block) {
			continue
		}
		for _, prior := range tsx.Statements(block) {
			if prior == current {
				break
			}
			if !ast.IsIfStatement(prior) || !terminatesBranch(prior.AsIfStatement().ThenStatement) {
				continue
			}
			condition := sharedmisc.UnwrapExpression(prior.Expression())
			if !ast.IsBinaryExpression(condition) {
				continue
			}
			binary := condition.AsBinaryExpression()
			kind := binary.OperatorToken.Kind
			if (isUpperBoundOperator(kind) && lengthOfCollection(binary.Left) && finiteLiteral(binary.Right)) ||
				(isLowerBoundOperator(kind) && finiteLiteral(binary.Left) && lengthOfCollection(binary.Right)) {
				return true
			}
		}
	}
	return false
}
