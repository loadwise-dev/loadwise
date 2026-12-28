package quality

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A directive belongs to the next line. Only descend through nodes whose leading
// trivia or contents include the directive.
func suppressedNode(source *ast.SourceFile, directive ast.CommentRange, kind ast.Kind) *ast.Node {
	line := tsx.ECMALine(source, directive.End()) + 1
	var found *ast.Node
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if node.Pos() > directive.Pos() || node.End() <= directive.End() {
			return false
		}
		if node.Kind == kind && tsx.ECMALine(source, tsx.Start(source, node)) == line {
			found = node
			return true
		}
		return node.ForEachChild(visit)
	}
	source.AsNode().ForEachChild(visit)
	return found
}

var fallthroughMarker = jsre.MustCompile(`^\/[/*]\s*falls?[ -]?through\s*(?:\*\/)?$`, "i")

func explainsFallthrough(source *ast.SourceFile, comments []ast.CommentRange, index int) bool {
	if index+1 >= len(comments) {
		return false
	}
	marker := comments[index+1]
	if !fallthroughMarker.Test(source.Text()[marker.Pos():marker.End()]) {
		return false
	}
	clause := suppressedNode(source, comments[index], ast.KindCaseClause)
	if clause == nil || marker.Pos() < clause.End() {
		return false
	}
	statements := clause.Statements()
	if len(statements) == 0 || !ast.IsExpressionStatement(statements[len(statements)-1]) {
		return false
	}
	clauses := clause.Parent.AsCaseBlock().Clauses.Nodes
	next := slices.Index(clauses, clause) + 1
	if next >= len(clauses) {
		return false
	}
	gap := source.Text()[clause.End():tsx.Start(source, clauses[next])]
	return strings.TrimSpace(gap) == source.Text()[marker.Pos():marker.End()]
}

var missingFieldMessage = jsre.MustCompile(`^missing required (?:key|field|property) ["']([\w$-]+)["']`, "i")

// A rejection assertion can state exactly which required key the test omitted.
func assertsMissingField(source *ast.SourceFile, directive ast.CommentRange) bool {
	if !strings.HasPrefix(strings.TrimLeft(source.Text()[directive.End():], " \t\r\n"), "{") {
		return false
	}
	object := suppressedNode(source, directive, ast.KindObjectLiteralExpression)
	if object == nil || !ast.IsCallExpression(object.Parent) {
		return false
	}
	expect := object.Parent.Parent
	if !isSingleExpect(expect) {
		return false
	}
	rejects := expect.Parent
	if !ast.IsPropertyAccessExpression(rejects) || rejects.Name().Text() != "rejects" || !ast.IsPropertyAccessExpression(rejects.Parent) {
		return false
	}
	matcher := rejects.Parent
	if !ast.IsCallExpression(matcher.Parent) || len(matcher.Parent.Arguments()) != 1 {
		return false
	}
	reason := matcher.Parent.Arguments()[0]
	switch matcher.Name().Text() {
	case "toThrow", "toThrowError":
	case "toSatisfy":
		reason = assertedErrorMessage(reason)
	default:
		return false
	}
	if reason == nil || !ast.IsStringLiteral(reason) {
		return false
	}
	match := missingFieldMessage.Exec(reason.Text())
	if match == nil {
		return false
	}
	field, _ := match.Group(1)
	return !slices.ContainsFunc(object.Properties(), func(property *ast.Node) bool { return mayDefineKey(property, field) })
}

func isSingleExpect(call *ast.Node) bool {
	return ast.IsCallExpression(call) && len(call.Arguments()) == 1 &&
		ast.IsIdentifier(call.Expression()) && call.Expression().Text() == "expect"
}

func assertedErrorMessage(callback *ast.Node) *ast.Node {
	if !ast.IsArrowFunction(callback) || len(tsx.Parameters(callback)) != 1 || !ast.IsBlock(callback.Body()) {
		return nil
	}
	parameter := tsx.Parameters(callback)[0].Name()
	if !ast.IsIdentifier(parameter) {
		return nil
	}
	for _, statement := range callback.Body().Statements() {
		if !ast.IsExpressionStatement(statement) || !ast.IsCallExpression(statement.Expression()) {
			continue
		}
		call := statement.Expression()
		matcher := call.Expression()
		if !ast.IsPropertyAccessExpression(matcher) || matcher.Name().Text() != "toMatch" || len(call.Arguments()) != 1 {
			continue
		}
		expect := matcher.Expression()
		if !isSingleExpect(expect) {
			continue
		}
		member := expect.Arguments()[0]
		if ast.IsPropertyAccessExpression(member) && member.Name().Text() == "message" &&
			ast.IsIdentifier(member.Expression()) && member.Expression().Text() == parameter.Text() {
			return call.Arguments()[0]
		}
	}
	return nil
}
