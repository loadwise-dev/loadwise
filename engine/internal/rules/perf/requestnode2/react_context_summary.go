package requestnode2

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Adding a second entry changes the list but leaves both the nonempty flag
// and the memoized action unchanged. Exposing the list or its size would differ.
func providesListSummary(value, state *ast.Node, bindings []*ast.Node, context *rule.Context) bool {
	fields, args := value.Properties(), tsx.Arguments(state)
	if len(fields) != 2 || len(args) != 1 || !ast.IsArrayLiteralExpression(args[0]) ||
		!ast.IsBindingElement(bindings[0]) || !ast.IsBindingElement(bindings[1]) {
		return false
	}
	var flag, action *ast.Node
	for _, property := range fields {
		if !(ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property)) || !ast.IsIdentifier(property.Name()) {
			return false
		}
		switch {
		case ast.IsShorthandPropertyAssignment(property):
			action = property.Name()
		case ast.IsPropertyAssignment(property):
			field := sharedmisc.UnwrapExpression(property.Initializer())
			if ast.IsIdentifier(field) {
				action = field
			} else if ast.IsBinaryExpression(field) {
				flag = field
			}
		}
	}
	if flag == nil || action == nil {
		return false
	}
	test := flag.AsBinaryExpression()
	if test.OperatorToken.Kind != ast.KindGreaterThanToken || !ast.IsNumericLiteral(test.Right) || test.Right.Text() != "0" ||
		!ast.IsPropertyAccessExpression(test.Left) || test.Left.Name().Text() != "length" ||
		!ast.IsIdentifier(test.Left.Expression()) || astkit.ValueDeclaration(test.Left.Expression(), context.Checker) != bindings[0] {
		return false
	}
	hook := sharedmisc.ConstInitializer(action, context.Checker)
	if hook == nil || !ast.IsCallExpression(hook) || !stableCallback(hook) {
		return false
	}
	name, imported := collections.ImportedName(hook.Expression(), context.Checker, collections.REACT_MODULES)
	if !imported || name != "useCallback" {
		return false
	}
	callback := sharedmisc.UnwrapExpression(tsx.Arguments(hook)[0])
	update := callback.Body()
	if ast.IsBlock(update) {
		statements := tsx.Statements(update)
		if len(statements) != 1 || !ast.IsExpressionStatement(statements[0]) {
			return false
		}
		update = statements[0].Expression()
	}
	if !ast.IsCallExpression(update) || !ast.IsIdentifier(update.Expression()) ||
		astkit.ValueDeclaration(update.Expression(), context.Checker) != bindings[1] || len(tsx.Arguments(update)) != 1 {
		return false
	}
	return appendsListEntry(tsx.Arguments(update)[0], callback, context)
}

func appendsListEntry(updater, callback *ast.Node, context *rule.Context) bool {
	if !ast.IsArrowFunction(updater) || len(tsx.Parameters(updater)) != 1 {
		return false
	}
	previous := tsx.Parameters(updater)[0]
	var condition *ast.Node
	result := updater.Body()
	if ast.IsBlock(result) {
		statements := tsx.Statements(result)
		if len(statements) == 0 {
			return false
		}
		result = statements[0]
		if ast.IsIfStatement(result) {
			condition = result.Expression()
			result = result.AsIfStatement().ThenStatement
			if ast.IsBlock(result) && len(tsx.Statements(result)) > 0 {
				result = tsx.Statements(result)[0]
			}
		}
		if !ast.IsReturnStatement(result) || result.Expression() == nil {
			return false
		}
		result = result.Expression()
	}
	if !ast.IsArrayLiteralExpression(result) || len(result.Elements()) != 2 {
		return false
	}
	spread, entry := result.Elements()[0], result.Elements()[1]
	if !ast.IsSpreadElement(spread) || !ast.IsIdentifier(spread.Expression()) || !ast.IsIdentifier(entry) ||
		astkit.ValueDeclaration(spread.Expression(), context.Checker) != previous {
		return false
	}
	argument := astkit.ValueDeclaration(entry, context.Checker)
	if argument == nil || !ast.IsParameterDeclaration(argument) || tsx.Parent(argument) != callback {
		return false
	}
	if condition == nil {
		return true
	}
	// A membership check still allows distinct entries. A capacity check
	// could limit the list to a single entry, so leave other guards alone.
	if ast.IsBinaryExpression(condition) {
		guard := condition.AsBinaryExpression()
		if guard.OperatorToken.Kind != ast.KindAmpersandAmpersandToken || !ast.IsIdentifier(guard.Left) {
			return false
		}
		flag := astkit.ValueDeclaration(guard.Left, context.Checker)
		// A boolean that also guards its own insertion can only add true once.
		if flag == nil || flag == argument || !ast.IsParameterDeclaration(flag) || tsx.Parent(flag) != callback {
			return false
		}
		condition = guard.Right
	}
	if !ast.IsPrefixUnaryExpression(condition) || condition.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken {
		return false
	}
	check := condition.AsPrefixUnaryExpression().Operand
	if !ast.IsCallExpression(check) || !ast.IsPropertyAccessExpression(check.Expression()) ||
		check.Expression().Name().Text() != "includes" || !ast.IsIdentifier(check.Expression().Expression()) {
		return false
	}
	args := tsx.Arguments(check)
	return len(args) == 1 && ast.IsIdentifier(args[0]) && astkit.ValueDeclaration(args[0], context.Checker) == argument &&
		astkit.ValueDeclaration(check.Expression().Expression(), context.Checker) == previous
}
