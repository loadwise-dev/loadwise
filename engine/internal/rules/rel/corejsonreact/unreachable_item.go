package corejsonreact

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// Assigning to `never` makes the compiler prove that a branch cannot run.
func followsNeverCheck(item *ast.Node) bool {
	statement := item.Parent
	for statement != nil && ast.IsParenthesizedExpression(statement) {
		statement = statement.Parent
	}
	if statement == nil || !ast.IsReturnStatement(statement) || !ast.IsBlock(statement.Parent) && !ast.IsDefaultClause(statement.Parent) {
		return false
	}
	for _, earlier := range statement.Parent.Statements() {
		if earlier == statement {
			return false
		}
		if assignsToNever(earlier) {
			return true
		}
	}
	return false
}

func assignsToNever(statement *ast.Node) bool {
	if ast.IsExpressionStatement(statement) {
		expression := statement.Expression()
		return ast.IsSatisfiesExpression(expression) && expression.Type().Kind == ast.KindNeverKeyword
	}
	if !ast.IsVariableStatement(statement) {
		return false
	}
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		if declaredType := declaration.Type(); declaredType != nil && declaredType.Kind == ast.KindNeverKeyword {
			return true
		}
	}
	return false
}
