package a11ycore

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A ref alone says nothing about controls. Require the same instance to
// supply a source and offer both actions on that ref in one decision.
func audioPlaybackChoice(file *ast.SourceFile, opening *ast.Node) bool {
	var ref *ast.Node
	for _, prop := range jsxProperties(opening) {
		if ast.IsJsxAttribute(prop) && attributeNameText(prop) == "ref" {
			ref = thisClickReference(prop)
		}
	}
	if ref == nil {
		return false
	}
	render := ast.GetThisContainer(ref, false, true)
	if !ast.IsMethodDeclaration(render) || !ast.IsClassLike(render.Parent) || tsx.HasModifier(render, ast.KindStaticKeyword) {
		return false
	}
	target := tsx.Text(file, ref) + ".current."
	var source, toggle bool
	var visit ast.Visitor
	visit = func(node *ast.Node) bool {
		if ast.IsClassLike(node) || ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsBinaryExpression(node) && ast.IsPropertyAccessExpression(node.AsBinaryExpression().Left) {
			binary := node.AsBinaryExpression()
			if binary.OperatorToken.Kind == ast.KindEqualsToken && tsx.Text(file, binary.Left) == target+"src" {
				source = true
			}
		}
		if ast.IsIfStatement(node) && node.AsIfStatement().ElseStatement != nil {
			choice := node.AsIfStatement()
			first, second := playbackCall(file, choice.ThenStatement), playbackCall(file, choice.ElseStatement)
			if first == target+"play" && second == target+"pause" || first == target+"pause" && second == target+"play" {
				toggle = true
			}
		}
		return source && toggle || node.ForEachChild(visit)
	}
	for _, member := range render.Parent.Members() {
		if !ast.IsPropertyDeclaration(member) || !ast.IsIdentifier(member.Name()) || tsx.HasModifier(member, ast.KindStaticKeyword) {
			continue
		}
		// Assigning a source on mount or update can start unsolicited playback.
		if member.Name().Text() == "componentDidMount" || member.Name().Text() == "componentDidUpdate" {
			continue
		}
		if handler := member.Initializer(); handler != nil && ast.IsArrowFunction(handler) && visit(handler.Body()) {
			return true
		}
	}
	return false
}

func playbackCall(file *ast.SourceFile, statement *ast.Node) string {
	if ast.IsBlock(statement) && len(tsx.Statements(statement)) > 0 {
		statement = tsx.Statements(statement)[0]
	}
	if !ast.IsExpressionStatement(statement) {
		return ""
	}
	call := statement.Expression()
	if ast.IsAwaitExpression(call) {
		call = call.Expression()
	}
	if ast.IsCallExpression(call) && ast.IsPropertyAccessExpression(call.Expression()) {
		return tsx.Text(file, call.Expression())
	}
	return ""
}
