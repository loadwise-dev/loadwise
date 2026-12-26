package a11ycore

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Check the nearest JSX click before resolving any fields. A matching name
// on another class or on a more distant wrapper is not enough.
func buttonForwardsParentClick(attribute *ast.Node, typeChecker *checker.Checker) bool {
	opening := attribute.Parent.Parent
	if !ast.IsIdentifier(opening.TagName()) || opening.TagName().Text() != "button" {
		return false
	}
	button := thisClickReference(attribute)
	if button == nil || ast.GetSourceFileOfNode(attribute).Identifiers["stopPropagation"] == "" {
		return false
	}
	parent := opening.Parent
	if ast.IsJsxOpeningElement(opening) {
		parent = parent.Parent
	}
	for ; ast.IsJsxElement(parent); parent = parent.Parent {
		for _, prop := range jsxProperties(jsxOpening(parent)) {
			if !ast.IsJsxAttribute(prop) {
				return false
			}
			if attributeNameText(prop) == "onClick" {
				action := thisClickReference(prop)
				return action != nil && delegatesClassClick(button, action, typeChecker)
			}
		}
	}
	return false
}

func thisClickReference(attribute *ast.Node) *ast.Node {
	value := attribute.Initializer()
	if value == nil || !ast.IsJsxExpression(value) || value.Expression() == nil {
		return nil
	}
	ref := value.Expression()
	if !ast.IsPropertyAccessExpression(ref) || ref.Expression().Kind != ast.KindThisKeyword {
		return nil
	}
	return ref
}

func delegatesClassClick(button, action *ast.Node, typeChecker *checker.Checker) bool {
	handler := localClickField(button, typeChecker)
	if handler == nil || !ast.IsBlock(handler.Body()) {
		return false
	}
	params, body := tsx.Parameters(handler), tsx.Statements(handler.Body())
	if len(params) != 1 || len(body) != 2 || !ast.IsIdentifier(params[0].Name()) ||
		params[0].Initializer() != nil || params[0].AsParameterDeclaration().DotDotDotToken != nil ||
		!ast.IsExpressionStatement(body[0]) || !ast.IsExpressionStatement(body[1]) {
		return false
	}
	file := ast.GetSourceFileOfNode(handler)
	if tsx.Text(file, body[0].Expression()) != params[0].Name().Text()+".stopPropagation()" ||
		tsx.Text(file, body[1].Expression()) != tsx.Text(file, action)+"()" {
		return false
	}
	target := localClickField(action, typeChecker)
	return target != nil && len(tsx.Parameters(target)) == 0
}
