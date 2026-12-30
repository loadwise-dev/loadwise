package shapes

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const mongooseLeanNote = "Returns plain objects instead of Mongoose Documents; confirm callers do not rely on document methods, virtuals, getters, or setters."

var mongooseChainMethods = map[string]bool{
	"collation": true, "comment": true, "hint": true, "limit": true, "maxTimeMS": true,
	"populate": true, "projection": true, "read": true, "select": true, "session": true,
	"setOptions": true, "skip": true, "sort": true, "where": true,
}

func mongooseLeanFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil || input.Finding == nil {
		return nil
	}
	if reason, _ := input.Finding.Get("contextualReason").(string); reason != "" {
		return nil
	}
	// The repository returns a plain object. Only its internal query has a lean method.
	if input.Finding.Get("confidenceReason") == evidence.HydratedProjection {
		return nil
	}
	source := input.File.Source
	nodeStart := fixkit.Start(source, input.Node)
	call := fixkit.Ancestor(input.Node, func(candidate *ast.Node) bool {
		return ast.IsCallExpression(candidate) && fixkit.Start(source, candidate) == nodeStart
	})
	if call == nil {
		return nil
	}
	callee := fixkit.UnwrapExpression(call.Expression())
	if callee == nil || !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	switch callee.Name().Text() {
	case "find", "findOne", "findById":
	default:
		return nil
	}

	current := call
	insertAt := current.End()
	for {
		parent := tsx.Parent(current)
		if parent == nil || !ast.IsPropertyAccessExpression(parent) || parent.Expression() != current {
			break
		}
		outer := tsx.Parent(parent)
		if outer == nil || !ast.IsCallExpression(outer) || outer.Expression() != parent {
			break
		}
		method := parent.Name().Text()
		if method == "lean" {
			return nil
		}
		if method == "exec" {
			insertAt = current.End()
			break
		}
		if !mongooseChainMethods[method] {
			return nil
		}
		current = outer
		insertAt = current.End()
	}

	return &sitefix.Result{
		Edits:          []sitefix.Edit{{Start: insertAt, End: insertAt, NewText: ".lean()"}},
		Note:           mongooseLeanNote,
		RequiresReview: true,
	}
}
