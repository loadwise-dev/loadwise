// Port of lib/performance/async/return-newline.ts.
package asyncasync

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const returnKeyword = "return"

func looksLikeValue(node *ast.Node) bool {
	value := skipOuterExpressions(node)
	if value.Kind == ast.KindIdentifier {
		return value.Text() != "undefined"
	}
	return ast.IsLiteralExpression(value) ||
		value.Kind == ast.KindObjectLiteralExpression ||
		value.Kind == ast.KindArrayLiteralExpression ||
		value.Kind == ast.KindPropertyAccessExpression ||
		value.Kind == ast.KindElementAccessExpression ||
		value.Kind == ast.KindTemplateExpression ||
		value.Kind == ast.KindTrueKeyword ||
		value.Kind == ast.KindFalseKeyword ||
		value.Kind == ast.KindNullKeyword ||
		value.Kind == ast.KindJsxElement ||
		value.Kind == ast.KindJsxSelfClosingElement ||
		value.Kind == ast.KindJsxFragment
}

func looksLikeReturnValue(statement *ast.Node) bool {
	if statement.Kind == ast.KindExpressionStatement && expressionOf(statement).Kind == ast.KindParenthesizedExpression {
		return looksLikeValue(expressionOf(statement))
	}
	// `{ key: value }` can parse as a block with a label. A semicolon after the
	// value or any additional statements make it look like an intentional block.
	if statement.Kind != ast.KindBlock || len(tsx.Statements(statement)) != 1 {
		return false
	}
	label := tsx.Statements(statement)[0]
	if label.Kind != ast.KindLabeledStatement {
		return false
	}
	labeled := label.Statement()
	return labeled.Kind == ast.KindExpressionStatement &&
		labeled.End() == expressionOf(labeled).End() &&
		looksLikeValue(expressionOf(labeled))
}

// CheckReturnNewline is checkReturnNewline.
func CheckReturnNewline(statement *ast.Node, context *rule.Context) {
	parent := tsx.Parent(statement)
	if statement.Expression() != nil || parent.Kind != ast.KindBlock {
		return
	}
	source := context.File
	start := context.Start(statement)
	end := statement.End()
	if end != start+len(returnKeyword) {
		return
	}

	siblings := tsx.Statements(parent)
	index := -1
	for position, sibling := range siblings {
		if sibling == statement {
			index = position
			break
		}
	}
	if index < 0 || index+1 >= len(siblings) {
		return
	}
	next := siblings[index+1]
	if !looksLikeReturnValue(next) {
		return
	}
	nextStart := context.Start(next)
	returnLine := tsx.ECMALine(source, start)
	nextLine := tsx.ECMALine(source, nextStart)
	gap := ""
	if nextStart > end {
		gap = context.Text[end:nextStart]
	}
	if nextLine != returnLine+1 || jskit.Trim(gap) != "" {
		return
	}

	context.Report(
		statement,
		"return-newline",
		"The newline after `return` inserts a semicolon, so this return supplies `undefined`. Start the intended value on the same line as `return`.",
		"",
		nil,
	)
}
