// Port of lib/maintainability/analysis/traversal-context.ts.
package architecture

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

var traversalOrder = map[ast.Kind]bool{
	ast.KindLessThanToken:          true,
	ast.KindLessThanEqualsToken:    true,
	ast.KindGreaterThanToken:       true,
	ast.KindGreaterThanEqualsToken: true,
}

func skipOuter(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// Restrict equivalence to simple storage locations. A computed key or call may change between
// reads.
func slot(node *ast.Node) (string, bool) {
	node = skipOuter(node)
	if ast.IsIdentifier(node) {
		return node.Text(), true
	}
	if ast.IsElementAccessExpression(node) {
		access := node.AsElementAccessExpression()
		if access.QuestionDotToken == nil && ast.IsIdentifier(access.Expression) && ast.IsIdentifier(access.ArgumentExpression) {
			return access.Expression.Text() + "[" + access.ArgumentExpression.Text() + "]", true
		}
	}
	return "", false
}

func assignment(statement *ast.Node) *ast.Node {
	if !ast.IsExpressionStatement(statement) {
		return nil
	}
	expression := statement.Expression()
	if ast.IsBinaryExpression(expression) && expression.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		return expression
	}
	return nil
}

func retainsExtreme(condition *ast.Node, statements []*ast.Node) bool {
	if !ast.IsBinaryExpression(condition) || !traversalOrder[condition.AsBinaryExpression().OperatorToken.Kind] || len(statements) != 1 {
		return false
	}
	comparison := condition.AsBinaryExpression()
	left, leftOk := slot(comparison.Left)
	right, rightOk := slot(comparison.Right)
	if !leftOk || !rightOk || left == right {
		return false
	}
	write := assignment(statements[0])
	if write == nil {
		return false
	}
	destination, destinationOk := slot(write.AsBinaryExpression().Left)
	value, valueOk := slot(write.AsBinaryExpression().Right)
	return (destinationOk && valueOk) && ((destination == left && value == right) || (destination == right && value == left))
}

func testsUnseen(condition *ast.Node, mark string) bool {
	node := skipOuter(condition)
	if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
		binary := node.AsBinaryExpression()
		return testsUnseen(binary.Left, mark) || testsUnseen(binary.Right, mark)
	}
	if ast.IsPrefixUnaryExpression(node) && node.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		operand, ok := slot(node.AsPrefixUnaryExpression().Operand)
		return ok && operand == mark
	}
	return false
}

func addsUnseen(condition *ast.Node, statements []*ast.Node) bool {
	if len(statements) != 2 {
		return false
	}
	mark := assignment(statements[0])
	if mark == nil {
		return false
	}
	markBinary := mark.AsBinaryExpression()
	if !ast.IsElementAccessExpression(markBinary.Left) ||
		!(markBinary.Right.Kind == ast.KindTrueKeyword || (ast.IsNumericLiteral(markBinary.Right) && markBinary.Right.Text() == "1")) {
		return false
	}
	location, locationOk := slot(markBinary.Left)
	if !locationOk || location == "" || !testsUnseen(condition, location) || !ast.IsExpressionStatement(statements[1]) {
		return false
	}
	if !ast.IsIdentifier(markBinary.Left.AsElementAccessExpression().ArgumentExpression) {
		return false
	}
	item := markBinary.Left.AsElementAccessExpression().ArgumentExpression.Text()
	appendCall := statements[1].Expression()
	if !ast.IsCallExpression(appendCall) {
		return false
	}
	call := appendCall.AsCallExpression()
	if !ast.IsPropertyAccessExpression(call.Expression) {
		return false
	}
	access := call.Expression.AsPropertyAccessExpression()
	arguments := call.Arguments.Nodes
	return ast.IsIdentifier(access.Expression) &&
		access.Name().Text() == "push" &&
		len(arguments) == 1 &&
		ast.IsIdentifier(arguments[0]) &&
		arguments[0].Text() == item
}

func TraversalLeaf(node *ast.Node, enclosingLoops int) bool {
	if enclosingLoops < 2 || !ast.IsIfStatement(node) {
		return false
	}
	ifStatement := node.AsIfStatement()
	if ifStatement.ElseStatement != nil {
		return false
	}
	var statements []*ast.Node
	if ast.IsBlock(ifStatement.ThenStatement) {
		statements = ifStatement.ThenStatement.Statements()
	} else {
		statements = []*ast.Node{ifStatement.ThenStatement}
	}
	return retainsExtreme(skipOuter(ifStatement.Expression), statements) || addsUnseen(ifStatement.Expression, statements)
}
