// Port of lib/performance/request/webhook-claims.ts.
// webhook-missing-idempotency-check: the early return that makes an atomic event claim a guard.
package requestframework

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ClaimBinding is the rows an atomic claim returns: `const claimed = ...returning()` holds them all, while
// `const [claimed] = ...returning()` holds only the first, which is undefined when nothing was claimed.
type ClaimBinding struct {
	Name     string
	FirstRow bool
}

func isClaimName(node *ast.Node, claim ClaimBinding) bool {
	return ast.IsIdentifier(node) && node.Text() == claim.Name
}

// `claimed.length === 0`, `claimed.length == 0` or `claimed.length < 1`.
func comparesLengthToEmpty(condition *ast.Node, isClaimLength func(node *ast.Node) bool) bool {
	if !ast.IsBinaryExpression(condition) {
		return false
	}
	binary := condition.AsBinaryExpression()
	if !isClaimLength(binary.Left) {
		return false
	}
	operator := binary.OperatorToken.Kind
	limit := callsyntax.SkipOuterExpressions(binary.Right)
	if !ast.IsNumericLiteral(limit) {
		return false
	}
	if operator == ast.KindLessThanToken {
		return limit.Text() == "1"
	}
	return (operator == ast.KindEqualsEqualsEqualsToken || operator == ast.KindEqualsEqualsToken) &&
		limit.Text() == "0"
}

// ReturnsWhenClaimEmpty is true for `if (!claimed.length) return`, `if (claimed.length === 0) throw ...` and
// `if (!claimed[0]) return`, or `if (!claimed) return` when only the first row is bound.
func ReturnsWhenClaimEmpty(statement *ast.Node, claim ClaimBinding) bool {
	if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil {
		return false
	}
	var exits func(branch *ast.Node) bool
	exits = func(branch *ast.Node) bool {
		if ast.IsReturnStatement(branch) || ast.IsThrowStatement(branch) {
			return true
		}
		if !ast.IsBlock(branch) {
			return false
		}
		statements := tsx.Statements(branch)
		return len(statements) > 0 && exits(statements[len(statements)-1])
	}
	if !exits(statement.AsIfStatement().ThenStatement) {
		return false
	}
	condition := callsyntax.SkipOuterExpressions(statement.AsIfStatement().Expression)
	isClaimLength := func(node *ast.Node) bool {
		inner := callsyntax.SkipOuterExpressions(node)
		return !claim.FirstRow &&
			ast.IsPropertyAccessExpression(inner) &&
			inner.Name().Text() == "length" &&
			isClaimName(tsx.Unreparse(inner.Expression()), claim)
	}
	if ast.IsPrefixUnaryExpression(condition) && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		operand := callsyntax.SkipOuterExpressions(condition.AsPrefixUnaryExpression().Operand)
		if claim.FirstRow {
			return isClaimName(operand, claim)
		}
		return isClaimLength(operand) ||
			(ast.IsElementAccessExpression(operand) && isClaimName(tsx.Unreparse(operand.Expression()), claim))
	}
	return comparesLengthToEmpty(condition, isClaimLength)
}
