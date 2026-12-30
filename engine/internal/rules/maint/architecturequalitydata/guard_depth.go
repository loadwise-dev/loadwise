package architecturequalitydata

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// All the enclosing control flow is iteration. A terminal guard can be clearer
// here than inside a helper that has to communicate which loop to leave.
func guardDepthContext(branch, body *ast.Node) string {
	if !ast.IsIfStatement(branch) || branch.AsIfStatement().ElseStatement != nil {
		return ""
	}
	parent := tsx.Parent(branch)
	if parent == nil || !ast.IsBlock(parent) || tsx.Parent(parent) == nil || !ast.IsIterationStatement(tsx.Parent(parent), false) {
		return ""
	}
	statements := tsx.Statements(parent)
	action := branch.AsIfStatement().ThenStatement
	if ast.IsBlock(action) && len(tsx.Statements(action)) == 1 {
		action = tsx.Statements(action)[0]
	}
	if len(statements) == 2 && statements[0] == branch && ast.IsContinueStatement(action) &&
		action.AsContinueStatement().Label == nil && appendsToResult(statements[1], body) {
		return "The loops skip unwanted items with a direct continue and append the rest to the returned array."
	}
	if len(statements) == 0 || statements[len(statements)-1] != branch {
		return ""
	}
	condition := branch.AsIfStatement().Expression
	if ast.IsBreakStatement(action) && loopCalculation(condition) && localCalculations(statements[:len(statements)-1]) {
		return "The only branch in these loops already uses a direct break."
	}
	if len(statements) == 1 && projectsToResultMap(condition, action, body) {
		return "The loops collect a guarded field directly into the result map."
	}
	return ""
}

func recordLocalCalculations(statement *ast.Node, locals map[string]bool) bool {
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		if !ast.IsIdentifier(declaration.Name()) || declaration.Initializer() == nil || !loopCalculation(declaration.Initializer()) {
			return false
		}
		locals[declaration.Name().Text()] = true
	}
	return true
}

func localCalculations(statements []*ast.Node) bool {
	locals := map[string]bool{}
	for _, statement := range statements {
		if ast.IsVariableStatement(statement) {
			if !recordLocalCalculations(statement, locals) {
				return false
			}
			continue
		}
		if !ast.IsExpressionStatement(statement) || !ast.IsBinaryExpression(statement.Expression()) {
			return false
		}
		binary := statement.Expression().AsBinaryExpression()
		if binary.OperatorToken.Kind != ast.KindEqualsToken || !ast.IsIdentifier(binary.Left) || !locals[binary.Left.Text()] || !loopCalculation(binary.Right) {
			return false
		}
	}
	return true
}

// Avoid hiding calls, short-circuiting or writes in the condition. Stay iterative
// for a long chain of arithmetic expressions.
func loopCalculation(condition *ast.Node) bool {
	pending := []*ast.Node{condition}
	for len(pending) > 0 {
		last := len(pending) - 1
		node := ast.SkipOuterExpressions(pending[last], ast.OEKAll)
		pending = pending[:last]
		if ast.IsIdentifier(node) || ast.IsNumericLiteral(node) {
			continue
		}
		if ast.IsElementAccessExpression(node) {
			pending = append(pending, node.Expression(), node.AsElementAccessExpression().ArgumentExpression)
			continue
		}
		if ast.IsConditionalExpression(node) {
			choice := node.AsConditionalExpression()
			pending = append(pending, choice.Condition, choice.WhenTrue, choice.WhenFalse)
			continue
		}
		if !ast.IsBinaryExpression(node) {
			return false
		}
		binary := node.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		if !ast.IsRelationalOperator(operator) && !ast.IsEqualityOperator(operator) && !ast.IsAdditiveOperator(operator) && !ast.IsMultiplicativeOperator(operator) {
			return false
		}
		pending = append(pending, binary.Left, binary.Right)
	}
	return true
}

// A method named set alone is weak evidence. Require a locally constructed
// map returned by this function and an unchanged value from the guard.
func projectsToResultMap(condition, action, body *ast.Node) bool {
	if !ast.IsPropertyAccessExpression(condition) || !ast.IsIdentifier(condition.Expression()) ||
		!ast.IsExpressionStatement(action) || !ast.IsCallExpression(action.Expression()) {
		return false
	}
	call := action.Expression().AsCallExpression()
	if !ast.IsPropertyAccessExpression(call.Expression) || call.Expression.Name().Text() != "set" ||
		!ast.IsIdentifier(call.Expression.Expression()) || len(call.Arguments.Nodes) != 2 {
		return false
	}
	for _, argument := range call.Arguments.Nodes {
		if !ast.IsPropertyAccessExpression(argument) || !ast.IsIdentifier(argument.Expression()) ||
			argument.Expression().Text() != condition.Expression().Text() {
			return false
		}
	}
	if call.Arguments.Nodes[1].Name().Text() != condition.Name().Text() || !ast.IsBlock(body) {
		return false
	}
	return returnsLocalCollection(body, call.Expression.Expression(), isMapConstructor)
}

// A guard followed by one append is already flat. Require a returned local
// array and unchanged values so we do not hide work done in the loop.
func appendsToResult(statement, body *ast.Node) bool {
	if !ast.IsExpressionStatement(statement) || !ast.IsCallExpression(statement.Expression()) {
		return false
	}
	call := statement.Expression().AsCallExpression()
	if !ast.IsPropertyAccessExpression(call.Expression) || call.Expression.Name().Text() != "push" ||
		!ast.IsIdentifier(call.Expression.Expression()) || len(call.Arguments.Nodes) != 1 {
		return false
	}
	value := call.Arguments.Nodes[0]
	if !ast.IsIdentifier(value) {
		if !ast.IsObjectLiteralExpression(value) || len(value.Properties()) == 0 {
			return false
		}
		for _, field := range value.Properties() {
			if !ast.IsShorthandPropertyAssignment(field) || field.AsShorthandPropertyAssignment().ObjectAssignmentInitializer != nil {
				return false
			}
		}
	}
	return returnsLocalCollection(body, call.Expression.Expression(), func(initializer *ast.Node) bool {
		return ast.IsArrayLiteralExpression(initializer) && len(initializer.Elements()) == 0
	})
}

func isMapConstructor(value *ast.Node) bool {
	return ast.IsNewExpression(value) && ast.IsIdentifier(value.Expression()) && value.Expression().Text() == "Map"
}

func returnsLocalCollection(body, receiver *ast.Node, matches func(*ast.Node) bool) bool {
	if !ast.IsBlock(body) {
		return false
	}
	statements := tsx.Statements(body)
	if len(statements) == 0 {
		return false
	}
	last := statements[len(statements)-1]
	if !ast.IsReturnStatement(last) || last.Expression() == nil || !ast.IsIdentifier(last.Expression()) || last.Expression().Text() != receiver.Text() {
		return false
	}
	for _, statement := range statements {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		list := statement.AsVariableStatement().DeclarationList
		if list.LoadFlags()&ast.NodeFlagsConst == 0 {
			continue
		}
		for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
			value := declaration.Initializer()
			if ast.IsIdentifier(declaration.Name()) && declaration.Name().Text() == receiver.Text() && value != nil &&
				matches(value) {
				return !resultShadowed(body, receiver, declaration.Name())
			}
		}
	}
	return false
}

// A loop binding can hide the returned collection at the set or push call.
func resultShadowed(body, receiver, binding *ast.Node) bool {
	scopes := jskit.NewSet[*ast.Node]()
	tsx.ForEachDescendant(body, func(node *ast.Node) {
		if node != binding && ast.IsIdentifier(node) && node.Text() == receiver.Text() && architecture.IntroducesBinding(node) {
			scopes.Add(architecture.BindingScope(node))
		}
	})
	return isShadowed(scopes, receiver)
}
