package architecturequalitydata

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Wrappers can observe a method's result without forcing the synchronous
// branch through an await. Both branches must pass the original value on.
func observesConditionalPromise(node *ast.Node, handlers *chainHandlers) bool {
	if !ast.IsReturnStatement(node) || handlers.base == nil || !ast.IsIdentifier(handlers.base) {
		return false
	}
	if ast.IsBlock(node.Parent) && len(tsx.Statements(node.Parent)) == 1 {
		node = node.Parent
	}
	if !ast.IsIfStatement(node.Parent) || node.Parent.AsIfStatement().ThenStatement != node {
		return false
	}
	branch := node.Parent.AsIfStatement()
	if !ast.IsBinaryExpression(branch.Expression) || branch.ElseStatement == nil {
		return false
	}
	test := branch.Expression.AsBinaryExpression()
	name := handlers.base.Text()
	return test.OperatorToken.Kind == ast.KindInstanceOfKeyword && ast.IsIdentifier(test.Left) && test.Left.Text() == name &&
		ast.IsIdentifier(test.Right) && test.Right.Text() == promiseName &&
		endsByReturning(branch.ElseStatement, name) && observesFulfilledValue(handlers.success)
}

func observesFulfilledValue(handler *ast.Node) bool {
	if handler == nil || (!ast.IsArrowFunction(handler) && !ast.IsFunctionExpression(handler)) || isAsyncFunction(handler) {
		return false
	}
	parameters := tsx.Parameters(handler)
	return len(parameters) == 1 && ast.IsIdentifier(parameters[0].Name()) &&
		endsByReturning(handler.Body(), parameters[0].Name().Text())
}

func endsByReturning(statement *ast.Node, name string) bool {
	if ast.IsBlock(statement) {
		statements := tsx.Statements(statement)
		if len(statements) == 0 {
			return false
		}
		statement = statements[len(statements)-1]
	}
	return ast.IsReturnStatement(statement) && statement.Expression() != nil &&
		ast.IsIdentifier(statement.Expression()) && statement.Expression().Text() == name
}
