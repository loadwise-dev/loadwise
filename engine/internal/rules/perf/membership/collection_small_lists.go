package membership

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/callsyntax"
)

// independentLookupInputs is independentLookupInputs: the lookup and the iteration input are different parameters
// of one function. The iteration input may be nil.
func independentLookupInputs(context *rule.Context, receiver *ast.Node, input *ast.Node) bool {
	lookup := callsyntax.SkipOuterExpressions(receiver)
	if input == nil {
		return false
	}
	iteration := callsyntax.SkipOuterExpressions(input)
	if lookup.Kind != ast.KindIdentifier || iteration.Kind != ast.KindIdentifier {
		return false
	}
	lookupBinding := valueDeclarationAt(context, lookup)
	iterationBinding := valueDeclarationAt(context, iteration)
	return lookupBinding != nil &&
		iterationBinding != nil &&
		lookupBinding != iterationBinding &&
		lookupBinding.Kind == ast.KindParameter &&
		iterationBinding.Kind == ast.KindParameter &&
		lookupBinding.Parent == iterationBinding.Parent
}
