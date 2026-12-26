package a11ycore

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var clickWrapperTags = map[string]bool{"div": true, "span": true, "li": true, "td": true, "tr": true, "section": true, "article": true}

func isClickAttribute(attribute *template.MarkupAttribute) bool { return attribute.Name == "onclick" }

// rendersNativeButton reports that the component a tag names is declared in a file the program holds and always
// renders a `<button>` without a handler of its own. A package component cannot be read and is not assumed to.
func rendersNativeButton(name *ast.Node, typeChecker *checker.Checker) bool {
	if typeChecker == nil || !ast.IsIdentifier(name) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || len(symbol.Declarations) != 1 {
		return false
	}
	function := symbol.Declarations[0]
	if ast.IsVariableDeclaration(function) {
		if function.Initializer() == nil {
			return false
		}
		function = unwrapExpression(function.Initializer())
	}
	if !ast.IsArrowFunction(function) && !ast.IsFunctionExpression(function) && !ast.IsFunctionDeclaration(function) {
		return false
	}
	return holdsPlainButton(onlyReturned(function))
}

// onlyReturned is what a function with one way out returns, nil for any other function.
func onlyReturned(function *ast.Node) *ast.Node {
	body := function.Body()
	if body == nil || !ast.IsBlock(body) {
		return body
	}
	statements := tsx.Statements(body)
	for index, statement := range statements {
		if ast.IsIfStatement(statement) || ast.IsSwitchStatement(statement) || ast.IsReturnStatement(statement) && index != len(statements)-1 {
			return nil
		}
	}
	if len(statements) == 0 || !ast.IsReturnStatement(statements[len(statements)-1]) {
		return nil
	}
	return statements[len(statements)-1].AsReturnStatement().Expression
}

// holdsPlainButton looks through intrinsic elements and fragments only, so a conditional or wrapped button does not
// count.
func holdsPlainButton(node *ast.Node) bool {
	if node == nil {
		return false
	}
	node = tsx.SkipParentheses(node)
	if ast.IsJsxFragment(node) {
		for _, child := range node.Children().Nodes {
			if holdsPlainButton(child) {
				return true
			}
		}
		return false
	}
	if !isElementNode(node) {
		return false
	}
	opening := jsxOpening(node)
	if !ast.IsIdentifier(opening.TagName()) || !template.IntrinsicTagPattern.Test(opening.TagName().Text()) {
		return false
	}
	isButton := opening.TagName().Text() == "button"
	for _, property := range jsxProperties(opening) {
		if !ast.IsJsxAttribute(property) {
			if isButton {
				return false
			}
			continue
		}
		switch attributeNameText(property) {
		case "onClick", "disabled", "hidden", "tabIndex":
			return false
		}
	}
	if isButton {
		return true
	}
	if ast.IsJsxElement(node) {
		for _, child := range node.Children().Nodes {
			if holdsPlainButton(child) {
				return true
			}
		}
	}
	return false
}
