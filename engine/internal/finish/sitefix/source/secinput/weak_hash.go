package secinput

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const weakHashNote = "Changing the hash algorithm changes output digests; verify no stored digests or external protocols require the legacy algorithm."

func isWeakHashAlgorithm(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "md5", "sha1", "sha-1":
		return true
	default:
		return false
	}
}

func isCreateHashCallee(expression *ast.Node) bool {
	callee := fixkit.UnwrapExpression(expression)
	if callee == nil {
		return false
	}
	if ast.IsIdentifier(callee) {
		return callee.Text() == "createHash"
	}
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text() == "createHash"
	}
	return false
}

func weakHashFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	nodeStart := fixkit.Start(source, input.Node)
	call := fixkit.Ancestor(input.Node, func(candidate *ast.Node) bool {
		return ast.IsCallExpression(candidate) && fixkit.Start(source, candidate) == nodeStart
	})
	if call == nil || len(call.Arguments()) == 0 || !isCreateHashCallee(call.Expression()) {
		return nil
	}
	arg := fixkit.UnwrapExpression(call.Arguments()[0])
	if arg == nil || !ast.IsStringLiteral(arg) {
		return nil
	}
	if !isWeakHashAlgorithm(arg.Text()) {
		return nil
	}
	start := fixkit.Start(source, arg)
	end := arg.End()
	if end <= start+1 {
		return nil
	}
	quote := text[start : start+1]
	if quote != "'" && quote != "\"" {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   start,
			End:     end,
			NewText: quote + "sha256" + quote,
		}},
		Note:           weakHashNote,
		RequiresReview: true,
	}
}
