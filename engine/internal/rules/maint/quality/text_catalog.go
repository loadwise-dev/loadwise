package quality

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// maxLinesPerEntry separates a table of texts from one long template: `register('page', { template: `...` })`.
const maxLinesPerEntry = 3

const textCatalogReason = "This file only hands one table of text to the program, as a translation catalog does. Its length is the number of entries."

// textCatalog is for a file whose statements are imports, a namespace set up, and exactly one table of strings that
// it assigns or registers: `registerLocale('tr', {...})` or `global.translations.nl = {...}`, possibly inside one
// wrapper function. Any declaration of behaviour makes it an ordinary module.
func textCatalog(source *ast.SourceFile) bool {
	entries, tables := 0, 0
	for _, statement := range unwrapped(tsx.Statements(source.AsNode())) {
		if ast.IsImportDeclaration(statement) || isDirective(statement) {
			continue
		}
		if !ast.IsExpressionStatement(statement) {
			return false
		}
		values, ok := handedValues(statement.Expression())
		if !ok {
			return false
		}
		for _, value := range values {
			count := textEntries(value)
			if count == 0 {
				return false
			}
			entries += count
			tables++
		}
	}
	return tables == 1 && entries*maxLinesPerEntry >= linesOfCode(source, source.AsNode())
}

// unwrapped is the body of `(function (global) {...})(window)`, or the statements themselves.
func unwrapped(statements []*ast.Node) []*ast.Node {
	if len(statements) != 1 || !ast.IsExpressionStatement(statements[0]) || !ast.IsCallExpression(statements[0].Expression()) {
		return statements
	}
	callee := ast.SkipParentheses(statements[0].Expression().Expression())
	if !isInlineFunction(callee) || !ast.IsBlock(callee.Body()) {
		return statements
	}
	return tsx.Statements(callee.Body())
}

// handedValues are the values, other than plain strings, that a top-level call or assignment hands over. ok is false
// for a statement that does anything else.
func handedValues(expression *ast.Node) (values []*ast.Node, ok bool) {
	if ast.IsCallExpression(expression) {
		if !isPlainCallee(expression.Expression()) {
			return nil, false
		}
		for _, argument := range tsx.Arguments(expression) {
			if !ast.IsStringLiteralLike(argument) {
				values = append(values, argument)
			}
		}
		return values, true
	}
	if !ast.IsBinaryExpression(expression) || expression.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return nil, false
	}
	value := expression.AsBinaryExpression().Right
	if isNamespaceSetUp(value) {
		return nil, true
	}
	return []*ast.Node{value}, true
}

// isPlainCallee is a dotted name, possibly through calls that take only strings: `app.module("texts").constant`. Any
// other callee can hold code: `app.controller("page", function () {...}).constant`.
func isPlainCallee(callee *ast.Node) bool {
	for {
		switch {
		case ast.IsIdentifier(callee):
			return true
		case ast.IsPropertyAccessExpression(callee), ast.IsElementAccessExpression(callee) && ast.IsStringLiteralLike(callee.AsElementAccessExpression().ArgumentExpression):
			callee = callee.Expression()
		case ast.IsCallExpression(callee) && !slices.ContainsFunc(tsx.Arguments(callee), isNotModuleName):
			callee = callee.Expression()
		default:
			return false
		}
	}
}

// isNamespaceSetUp is for `global.translations || {}`.
func isNamespaceSetUp(value *ast.Node) bool {
	if !ast.IsBinaryExpression(value) || value.AsBinaryExpression().OperatorToken.Kind != ast.KindBarBarToken {
		return false
	}
	fallback := value.AsBinaryExpression().Right
	return isPlainCallee(value.AsBinaryExpression().Left) && ast.IsObjectLiteralExpression(fallback) && len(fallback.Properties()) == 0
}

// textEntries counts the texts of an object whose every value is text or another such object. It is 0 for all else.
func textEntries(node *ast.Node) int {
	if !ast.IsObjectLiteralExpression(node) {
		return 0
	}
	entries := 0
	for _, property := range node.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return 0
		}
		if isText(property.Initializer()) {
			entries++
			continue
		}
		nested := textEntries(property.Initializer())
		if nested == 0 {
			return 0
		}
		entries += nested
	}
	return entries
}

// isText is a string, or one split over lines with `+`.
func isText(node *ast.Node) bool {
	for ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		if !ast.IsStringLiteralLike(node.AsBinaryExpression().Right) {
			return false
		}
		node = node.AsBinaryExpression().Left
	}
	return ast.IsStringLiteralLike(node)
}
