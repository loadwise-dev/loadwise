package rel

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const numericSortNote = "Orders numbers ascending; switch to (a, b) => b - a for descending order, or handle NaN/undefined if present."

func numericSortFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	call := fixkit.CalleeCall(input.Node)
	if call == nil {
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
	// The array-type proof reports the method name. Also accept the call's start.
	if input.Node != callee.Name() && fixkit.Start(source, input.Node) != fixkit.Start(source, call) {
		return nil
	}
	arguments := call.ArgumentList()
	if arguments == nil || len(arguments.Nodes) != 0 {
		return nil
	}
	// A parenthesis in a leading comment is not the argument list. Only replace
	// whitespace inside a complete call, preserving comments on either side.
	closeParen := call.End() - 1
	if closeParen < arguments.Pos() || text[closeParen] != ')' || jskit.Trim(text[arguments.Pos():closeParen]) != "" {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   arguments.Pos(),
			End:     closeParen,
			NewText: "(a, b) => a - b",
		}},
		Note:           numericSortNote,
		RequiresReview: true,
	}
}
