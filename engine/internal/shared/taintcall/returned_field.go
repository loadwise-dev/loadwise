package taintcall

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taint"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// returnedObjectCall is the call that built the object a field is read from: `read(id)` for `post` in
// `const post = await read(id)`, or nil when the object can have changed since.
func returnedObjectCall(object *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := securitybindings.StripExpression(object)
	if ast.IsIdentifier(value) {
		declaration := taintpath.DeclarationOf(value, typeChecker)
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
			return nil
		}
		scope := tsx.FindAncestor(declaration, isFunctionOrSourceFile)
		if scope == nil || len(taint.FieldWritesTo(declaration, scope, typeChecker)) > 0 {
			return nil
		}
		value = securitybindings.StripExpression(declaration.Initializer())
	}
	if value != nil && ast.IsAwaitExpression(value) {
		value = securitybindings.StripExpression(value.Expression())
	}
	if value == nil || !ast.IsCallExpression(value) {
		return nil
	}
	return value
}

// leavesFieldClean is true when a project function returns an object it fills itself and no argument reaches this one
// field: `read(slug).title` where `read` stores the slug only in `items.slug`.
func leavesFieldClean(
	fn *ast.Node,
	field string,
	state model.TaintState,
	summaries model.TaintSummaries,
	resolve func(node *ast.Node, state model.TaintState) *model.TaintResult,
) bool {
	summaryKind := state.SinkKind + model.SinkKind("."+field)
	if state.Decoded {
		summaryKind += "+decoded"
	}
	reaches := summaries.ReturnSummary(fn, summaryKind, func(expression *ast.Node, index int) bool {
		result := resolve(expression, model.TaintState{SinkKind: state.SinkKind, Summary: &model.SummaryState{Fn: fn, Index: index}, Decoded: state.Decoded})
		if result == nil || result.ObjectFields == nil {
			return result != nil
		}
		return ObjectField(result, &field) != nil
	})
	return len(reaches) == 0
}
