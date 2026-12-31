package maint

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// countedEdit is an edit with the number of decisions it removes.
type countedEdit struct {
	sitefix.Edit
	removed int
}

var comparisonOperators = map[string]bool{
	"===": true, "!==": true, "==": true, "!=": true, "<": true, "<=": true, ">": true, ">=": true, "in": true, "instanceof": true,
}

// booleanLiteral is 1 for true, 0 for false and -1 for anything else.
func booleanLiteral(expression *ast.Node) int {
	switch expression.Kind {
	case ast.KindTrueKeyword:
		return 1
	case ast.KindFalseKeyword:
		return 0
	}
	return -1
}

func asBoolean(written *ast.Node, positive bool) string {
	// `(a === b)` is already a boolean; converting the parenthesized form would give `!!(a === b)`.
	condition := withoutParentheses(written)
	conditionText := text(condition)
	notOperator := condition.Kind == ast.KindPrefixUnaryExpression && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
	if positive && notOperator {
		return conditionText
	}
	if positive && ast.IsBinaryExpression(condition) && comparisonOperators[text(condition.AsBinaryExpression().OperatorToken)] {
		return conditionText
	}
	tight := false
	switch condition.Kind {
	case ast.KindIdentifier, ast.KindPropertyAccessExpression, ast.KindElementAccessExpression, ast.KindCallExpression,
		ast.KindParenthesizedExpression:
		tight = true
	}
	tight = tight || notOperator
	prefix := "!"
	if positive {
		prefix = "!!"
	}
	if tight {
		return prefix + conditionText
	}
	return prefix + "(" + conditionText + ")"
}

func returnedValue(statement *ast.Node) *ast.Node {
	if statement.Kind == ast.KindBlock {
		if statements := tsx.Statements(statement); len(statements) == 1 {
			statement = statements[0]
		}
	}
	if statement.Kind == ast.KindReturnStatement {
		return tsx.Unreparse(statement.Expression())
	}
	return nil
}

// shortCircuitReturn is the value returned on the short-circuited path, with truth conversion.
func shortCircuitReturn(condition *ast.Node, matched *ast.Node, fallback *ast.Node) (string, bool) {
	whenMatched := booleanLiteral(matched)
	otherwise := booleanLiteral(fallback)
	if whenMatched == otherwise {
		return "", false
	}
	if whenMatched != -1 && otherwise != -1 {
		return asBoolean(condition, whenMatched == 1), true
	}
	useOr := whenMatched == 1
	if whenMatched == -1 {
		useOr = otherwise == 1
	}
	value := fallback
	if whenMatched == -1 {
		value = matched
	}
	converted := asBoolean(condition, whenMatched == 1 || otherwise == 0)
	right := logicalOperand(value)
	if useOr && ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
		right = "(" + right + ")"
	}
	if useOr {
		return converted + " || " + right, true
	}
	return converted + " && " + right, true
}

var (
	commentMarker = regexp.MustCompile(`//|/\*`)
	lineBreak     = regexp.MustCompile(`[\r\n]`)
)

func booleanGuardReturns(block *ast.Node, fn *ast.Node) []countedEdit {
	source := sourceOf(block)
	// Changing the number of returns can change TypeScript's inferred type predicates.
	if typeScriptFile.MatchString(source.FileName()) {
		if returnType := tsx.DeclaredType(fn); returnType == nil || returnType.Kind != ast.KindBooleanKeyword {
			return nil
		}
	}
	text := source.Text()
	statements := tsx.Statements(block)
	var edits []countedEdit
	for index := 1; index < len(statements); index++ {
		previous, next := statements[index-1], statements[index]
		if previous.Kind != ast.KindIfStatement || previous.AsIfStatement().ElseStatement != nil ||
			next.Kind != ast.KindReturnStatement || next.Expression() == nil {
			continue
		}
		matched := returnedValue(previous.AsIfStatement().ThenStatement)
		if matched == nil || !ownsLines(previous) || !ownsLines(next) {
			continue
		}
		editStart := start(previous)
		original := slice(text, editStart, next.End())
		if commentMarker.MatchString(original) {
			continue
		}
		condition := tsx.Unreparse(previous.AsIfStatement().Expression)
		returned := tsx.Unreparse(next.Expression())
		value, ok := shortCircuitReturn(condition, matched, returned)
		if !ok || lineBreak.MatchString(value) {
			continue
		}
		replacement := "return " + value
		if strings.HasSuffix(original, ";") {
			replacement += ";"
		}
		clauses := clauseCount(condition)
		if booleanLiteral(matched) == -1 {
			clauses += clauseCount(matched)
		}
		if booleanLiteral(returned) == -1 {
			clauses += clauseCount(returned)
		}
		if readableCondition(indentationAt(text, editStart)+replacement, clauses) {
			edits = append(edits, countedEdit{Edit: sitefix.Edit{Start: editStart, End: next.End(), NewText: replacement}, removed: 1})
		}
	}
	return edits
}
