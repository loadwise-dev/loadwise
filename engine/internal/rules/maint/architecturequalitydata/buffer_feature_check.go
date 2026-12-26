package architecturequalitydata

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// The factories that replace `new Buffer()`.
var replacementFactories = map[string]bool{"from": true, "alloc": true, "allocUnsafe": true}

// inMissingFactoryBranch tells whether node runs only where a feature check found a replacement factory missing:
// `typeof Buffer.from === 'function' ? Buffer.from(text) : new Buffer(text)` or `if (Buffer.alloc) ... else ...`.
// A function created inside that branch runs only there too.
func inMissingFactoryBranch(node *ast.Node) bool {
	for child, parent := node, node.Parent; parent != nil; child, parent = parent, parent.Parent {
		if isMissingFactoryBranch(parent, child) {
			return true
		}
	}
	return false
}

func isMissingFactoryBranch(parent, child *ast.Node) bool {
	var condition, whenPresent, whenMissing *ast.Node
	switch {
	case ast.IsConditionalExpression(parent):
		expression := parent.AsConditionalExpression()
		condition, whenPresent, whenMissing = expression.Condition, expression.WhenTrue, expression.WhenFalse
	case ast.IsIfStatement(parent):
		statement := parent.AsIfStatement()
		condition, whenPresent, whenMissing = statement.Expression, statement.ThenStatement, statement.ElseStatement
	default:
		return false
	}
	present, tested := factoryTest(condition)
	if !tested {
		return false
	}
	if !present {
		whenMissing = whenPresent
	}
	return child == whenMissing
}

// factoryTest reports whether condition is true exactly when a replacement factory exists (present) or exactly when it
// is missing, and tested false when condition checks something else.
func factoryTest(condition *ast.Node) (present bool, tested bool) {
	condition = ast.SkipParentheses(condition)
	if replacementFactories[bufferFactory(condition)] {
		return true, true
	}
	if ast.IsPrefixUnaryExpression(condition) && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		present, tested = factoryTest(condition.AsPrefixUnaryExpression().Operand)
		return !present, tested
	}
	if !ast.IsBinaryExpression(condition) {
		return false, false
	}
	binary := condition.AsBinaryExpression()
	if !isTypeofFactory(binary.Left, binary.Right) && !isTypeofFactory(binary.Right, binary.Left) {
		return false, false
	}
	switch binary.OperatorToken.Kind {
	case ast.KindEqualsEqualsEqualsToken, ast.KindEqualsEqualsToken:
		return true, true
	case ast.KindExclamationEqualsEqualsToken, ast.KindExclamationEqualsToken:
		return false, true
	}
	return false, false
}

// isTypeofFactory matches `typeof Buffer.from` compared with 'function'.
func isTypeofFactory(operand, literal *ast.Node) bool {
	operand, literal = ast.SkipParentheses(operand), ast.SkipParentheses(literal)
	return ast.IsTypeOfExpression(operand) && replacementFactories[bufferFactory(ast.SkipParentheses(operand.Expression()))] &&
		ast.IsStringLiteralLike(literal) && literal.Text() == "function"
}
