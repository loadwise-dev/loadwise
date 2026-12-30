package coresuspicious

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// valueLeftUnset is the declaration `let value;` directly before `try { value = load(); } catch { log }`: the one
// thing the try block does is fill the variable, so a failure leaves it undefined.
func valueLeftUnset(tryStatement *ast.Node) *ast.Node {
	parent := tsx.Parent(tryStatement)
	tryBlock, _, finallyBlock := tryParts(tryStatement)
	targets, plain := plainAssignments(tsx.Statements(tryBlock))
	if !plain || len(targets) != 1 || finallyBlock != nil || !isBlockOrSourceFile(parent) {
		return nil
	}
	siblings := tsx.Statements(parent)
	for _, statement := range siblings[:indexOf(siblings, tryStatement)] {
		if statement.Kind != ast.KindVariableStatement {
			continue
		}
		for _, declaration := range declarationsOf(statement) {
			if name := declarationName(declaration); name != nil && name.Text() == targets[0] && declaration.Initializer() == nil {
				return declaration
			}
		}
	}
	return nil
}

// A failed parse leaves the local undefined. Only optional reads of that binding can rely on that fallback.
func optionalParseResult(context *rule.Context, tryStatement *ast.Node) bool {
	if context.Checker == nil {
		return false
	}
	statements := tsx.Statements(tryStatement.AsTryStatement().TryBlock)
	if len(statements) != 1 || !ast.IsExpressionStatement(statements[0]) {
		return false
	}
	declaration := valueLeftUnset(tryStatement)
	if declaration == nil {
		return false
	}
	assignment := expressionOf(statements[0]).AsBinaryExpression()
	parse := sharedmisc.UnwrapExpression(tsx.Unreparse(assignment.Right))
	if !ast.IsCallExpression(parse) || !isJSONParser(context, sharedmisc.UnwrapExpression(expressionOf(parse))) {
		return false
	}
	read := false
	for _, use := range requestnode.BindingUses(declaration, context.Checker) {
		if use == tsx.Unreparse(assignment.Left) {
			continue
		}
		parent := tsx.Parent(use)
		if use.Pos() < tryStatement.End() || (!ast.IsPropertyAccessExpression(parent) && !ast.IsElementAccessExpression(parent)) ||
			parent.QuestionDotToken() == nil || expressionOf(parent) != use {
			return false
		}
		read = true
	}
	return read
}

// runsWithStatement says the node is evaluated whenever its statement runs: no branch, loop body, function or try
// block stands between them.
func runsWithStatement(node, statement *ast.Node) bool {
	for child, parent := node, tsx.Parent(node); child != statement; child, parent = parent, tsx.Parent(parent) {
		if ast.IsOuterExpression(parent, ast.OEKAll) {
			continue
		}
		switch parent.Kind {
		case ast.KindVariableStatement, ast.KindVariableDeclarationList, ast.KindVariableDeclaration, ast.KindExpressionStatement,
			ast.KindReturnStatement, ast.KindAwaitExpression, ast.KindNewExpression, ast.KindPropertyAssignment, ast.KindObjectLiteralExpression,
			ast.KindArrayLiteralExpression, ast.KindSpreadAssignment, ast.KindSpreadElement,
			ast.KindTemplateExpression, ast.KindTemplateSpan:
		case ast.KindPropertyAccessExpression, ast.KindElementAccessExpression, ast.KindCallExpression:
			// A nullish receiver skips computed keys and arguments. The receiver still runs unless an outer guard skips it.
			if ast.IsOptionalChain(parent) && child != expressionOf(parent) {
				return false
			}
		case ast.KindForOfStatement:
			if child != tsx.Unreparse(parent.AsForInOrOfStatement().Expression) {
				return false
			}
		case ast.KindIfStatement:
			if child != tsx.Unreparse(parent.AsIfStatement().Expression) {
				return false
			}
		case ast.KindBinaryExpression:
			if child != tsx.Unreparse(parent.AsBinaryExpression().Left) && (isShortCircuit(parent) || ast.IsLogicalOrCoalescingAssignmentOperator(parent.AsBinaryExpression().OperatorToken.Kind)) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// readsProperty reports `value.name` and `value[name]`, which throw when value is undefined.
func readsProperty(identifier *ast.Node) bool {
	value := sharedmisc.OutermostExpression(identifier)
	parent := tsx.Parent(value)
	return (parent.Kind == ast.KindPropertyAccessExpression || parent.Kind == ast.KindElementAccessExpression) &&
		expressionOf(parent) == value && parent.QuestionDotToken() == nil
}

// failsOnMissingValue proves that hiding the error does not keep the code going: the first use of the variable the
// try block should have filled reads a property of undefined.
func failsOnMissingValue(context *rule.Context, tryStatement *ast.Node) bool {
	declaration := valueLeftUnset(tryStatement)
	if declaration == nil || context.Checker == nil || writeCount(declaration, context) != 1 {
		return false
	}
	name := declarationName(declaration)
	symbol := sharedmisc.SymbolOf(name, context.Checker)
	siblings := tsx.Statements(tsx.Parent(tryStatement))
	for _, statement := range siblings[indexOf(siblings, tryStatement)+1:] {
		var firstUse *ast.Node
		walkNodes(statement, func(node *ast.Node) bool {
			if firstUse == nil && node.Kind == ast.KindIdentifier && node.Text() == name.Text() &&
				sharedmisc.SymbolOf(node, context.Checker) == symbol {
				firstUse = node
			}
			return firstUse != nil
		})
		if firstUse != nil {
			return readsProperty(firstUse) && runsWithStatement(firstUse, statement)
		}
		if mayLeave(statement) {
			return false
		}
	}
	return false
}

// writeCount counts the assignments to a variable: with a second one, the value may be set before the try block runs.
func writeCount(declaration *ast.Node, context *rule.Context) int {
	count := 0
	for _, use := range requestnode.BindingUses(declaration, context.Checker) {
		parent := tsx.Parent(use)
		if parent.Kind == ast.KindBinaryExpression && ast.IsAssignmentOperator(parent.AsBinaryExpression().OperatorToken.Kind) &&
			tsx.Unreparse(parent.AsBinaryExpression().Left) == use {
			count++
		}
	}
	return count
}

// mayLeave reports a statement that can end the function before the variable is read, for instance after the catch
// block recorded the failure in another variable.
func mayLeave(statement *ast.Node) bool {
	leaves := false
	walkNodes(statement, func(node *ast.Node) bool {
		switch node.Kind {
		case ast.KindReturnStatement, ast.KindThrowStatement, ast.KindBreakStatement, ast.KindContinueStatement:
			leaves = true
		}
		return leaves
	})
	return leaves
}
