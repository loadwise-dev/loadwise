package rel

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const numericSortNote = "Orders numbers ascending; switch to (a, b) => b - a for descending order, or handle NaN/undefined if present."

func numericSortFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	nodeStart := fixkit.Start(source, input.Node)
	call := fixkit.Ancestor(input.Node, func(candidate *ast.Node) bool {
		return ast.IsCallExpression(candidate) && fixkit.Start(source, candidate) == nodeStart
	})
	if call == nil || len(call.Arguments()) != 0 {
		return nil
	}
	callee := fixkit.UnwrapExpression(call.Expression())
	if callee == nil || !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	method := callee.Name().Text()
	if method != "sort" && method != "toSorted" {
		return nil
	}
	relOpen := strings.IndexByte(text[callee.End():call.End()], '(')
	if relOpen < 0 {
		return nil
	}
	openParen := callee.End() + relOpen
	if fixkit.HasCommentBetween(text, openParen, call.End()) {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   openParen,
			End:     call.End(),
			NewText: "((a, b) => a - b)",
		}},
		Note:           numericSortNote,
		RequiresReview: true,
	}
}
