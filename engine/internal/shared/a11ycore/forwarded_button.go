package a11ycore

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Most button components hand their caller's onClick to the native button. Where the caller passes none, the click of
// that button travels on to whatever surrounds the component.

// Attributes of the button itself that replace the click, keep the keys away or take it out of reach.
var reachChangingProps = []string{"onClickCapture", "disabled", "hidden", "inert", "tabIndex"}

// rendersForwardingButton reports a component of the project whose only return holds a native button that gets no
// click handler of its own. The component names each prop it takes, so what the element spreads into it reaches the
// button only as that onClick, and a spread that may hold one is refused: that handler could stop the click.
func rendersForwardingButton(opening *ast.Node, typeChecker *checker.Checker) bool {
	if typeChecker == nil {
		return false
	}
	function := componentFunction(opening.TagName(), typeChecker)
	return function != nil && takesNamedPropsOnly(function) && holdsForwardingButton(onlyReturned(function), typeChecker) &&
		!slices.ContainsFunc(jsxProperties(opening), func(property *ast.Node) bool { return mayBringClick(property, typeChecker) })
}

// mayBringClick is true for `{...item}` unless the type of item is known and has no onClick.
func mayBringClick(property *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsJsxSpreadAttribute(property) {
		return false
	}
	spread := typeChecker.GetTypeAtLocation(property.Expression())
	return spread == nil || spread.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown) != 0 ||
		typeChecker.GetPropertyOfType(spread, "onClick") != nil
}

// takesNamedPropsOnly is true for `({ label, onClick }) => ...`, without a rest element.
func takesNamedPropsOnly(function *ast.Node) bool {
	parameters := function.Parameters()
	if len(parameters) != 1 {
		return false
	}
	pattern := parameters[0].Name()
	return pattern != nil && ast.IsObjectBindingPattern(pattern) &&
		!slices.ContainsFunc(pattern.AsBindingPattern().Elements.Nodes, func(element *ast.Node) bool {
			return element.AsBindingElement().DotDotDotToken != nil
		})
}

// componentFunction is the one function the component's name is declared as, nil for any other declaration.
func componentFunction(name *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsIdentifier(name) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || len(symbol.Declarations) != 1 {
		return nil
	}
	function := symbol.Declarations[0]
	if ast.IsVariableDeclaration(function) {
		if function.Initializer() == nil {
			return nil
		}
		function = unwrapExpression(function.Initializer())
	}
	if !ast.IsArrowFunction(function) && !ast.IsFunctionExpression(function) && !ast.IsFunctionDeclaration(function) {
		return nil
	}
	return function
}

func holdsForwardingButton(node *ast.Node, typeChecker *checker.Checker) bool {
	if node == nil {
		return false
	}
	node = tsx.SkipParentheses(node)
	if ast.IsJsxFragment(node) {
		return slices.ContainsFunc(node.Children().Nodes, func(child *ast.Node) bool { return holdsForwardingButton(child, typeChecker) })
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
		name := attributeNameText(property)
		if isButton && name == "onClick" && forwardsCallersClick(property, typeChecker) {
			continue
		}
		if name == "onClick" || strings.HasPrefix(name, "onKey") || slices.Contains(reachChangingProps, name) {
			return false
		}
	}
	if isButton {
		return true
	}
	return ast.IsJsxElement(node) && slices.ContainsFunc(node.Children().Nodes, func(child *ast.Node) bool {
		return holdsForwardingButton(child, typeChecker)
	})
}

// forwardsCallersClick accepts `onClick={onClick}` for a destructured prop without a default.
func forwardsCallersClick(attribute *ast.Node, typeChecker *checker.Checker) bool {
	written := attribute.Initializer()
	if written == nil || !ast.IsJsxExpression(written) || written.Expression() == nil {
		return false
	}
	value := tsx.SkipParentheses(written.Expression())
	if !ast.IsIdentifier(value) || value.Text() != "onClick" {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(value)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return false
	}
	binding := symbol.Declarations[0]
	return ast.IsBindingElement(binding) && binding.Initializer() == nil && binding.AsBindingElement().PropertyName == nil &&
		ast.IsParameterDeclaration(binding.Parent.Parent)
}
