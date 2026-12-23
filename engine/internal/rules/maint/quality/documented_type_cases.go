package quality

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var typeCasePath = jsre.MustCompile(`(?:^|[/\\])(?:type[-_]?tests?|test-d|dtslint)[/\\]`, "i")

// Type fixtures can describe several adjacent negative cases with one note.
// Require the note to name the API, the member under test and its possible undefined value.
func documentedTypeCases(source *ast.SourceFile, file string, comments []ast.CommentRange) map[int]bool {
	if !typeCasePath.Test(file) || !strings.Contains(source.Text(), "undefined") {
		return nil
	}
	statements := tsx.Statements(source.AsNode())
	line := func(position int) int { return tsx.ECMALine(source, position) }
	explained := make(map[int]bool)
	next := 0
	for index, note := range comments {
		text := source.Text()[note.Pos():note.End()]
		if !strings.Contains(text, "undefined") || !startsItsLine(source, note.Pos()) {
			continue
		}
		words := wordSeparator.Split(text)
		if !slices.Contains(words, "undefined") || taskComment.Test(text) {
			continue
		}
		for next < len(statements) && statements[next].End() <= note.Pos() {
			next++
		}
		previous := note.End()
		for current := index + 1; current < len(comments) && next+1 < len(statements); current++ {
			directive := comments[current]
			kind, _, _ := suppressionReason(source.Text()[directive.Pos():directive.End()])
			setup, assertion := statements[next], statements[next+1]
			if kind != "expect-error" || line(tsx.Start(source, setup)) != line(previous)+1 ||
				line(directive.Pos()) != line(setup.End())+1 || line(tsx.Start(source, assertion)) != line(directive.End())+1 ||
				!checksUndefinedMember(setup, assertion, words) {
				break
			}
			explained[current] = true
			previous = assertion.End()
			next += 2
		}
	}
	return explained
}

func checksUndefinedMember(setup, assertion *ast.Node, words []string) bool {
	if !ast.IsVariableStatement(setup) || !ast.IsExpressionStatement(assertion) || !ast.IsBinaryExpression(assertion.Expression()) {
		return false
	}
	declarations := setup.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 || !ast.IsIdentifier(declarations[0].Name()) {
		return false
	}
	call := declarations[0].Initializer()
	if call == nil || !ast.IsCallExpression(call) || len(call.TypeArguments()) == 0 {
		return false
	}
	factory := call.Expression()
	if ast.IsPropertyAccessExpression(factory) {
		factory = factory.Name()
	}
	assignment := assertion.Expression().AsBinaryExpression()
	if !ast.IsIdentifier(factory) || !slices.Contains(words, factory.Text()) ||
		assignment.OperatorToken.Kind != ast.KindEqualsToken || !ast.IsPropertyAccessExpression(assignment.Left) {
		return false
	}
	member := assignment.Left.Expression()
	return ast.IsPropertyAccessExpression(member) && slices.Contains(words, member.Name().Text()) &&
		ast.IsIdentifier(member.Expression()) && member.Expression().Text() == declarations[0].Name().Text()
}
