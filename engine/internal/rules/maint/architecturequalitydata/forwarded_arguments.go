package architecturequalitydata

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const forwardedArgumentsReason = "This function only passes its `arguments` on whole to another call and never reads them itself, so a rest parameter would behave the same at run time."

// Methods of these built-ins work on the values, as `Math.max(...arguments)` does, instead of handing a call on.
var valueBuiltins = map[string]bool{"Array": true, "Math": true, "Object": true, "String": true}

// These methods copy the values into a list, which a rest parameter already is.
var collectingMethods = map[string]bool{"push": true, "unshift": true, "splice": true, "concat": true}

// forwardedArgumentsContext needs every `arguments` of the function to be `...arguments` in a call or the list given to `.apply`.
func forwardedArgumentsContext(owner *ast.Node) string {
	readsArguments := maintanalysis.SearchNodes(owner, func(node *ast.Node) model.WalkStep {
		if isArgumentsReference(node) && argumentsOwner(node) == owner && !isPassedOnWhole(node) {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
	if readsArguments {
		return ""
	}
	return forwardedArgumentsReason
}

func isPassedOnWhole(node *ast.Node) bool {
	value := sharedmisc.OutermostExpression(node)
	parent := tsx.Parent(value)
	if ast.IsSpreadElement(parent) {
		call := tsx.Parent(parent)
		return (ast.IsCallExpression(call) || ast.IsNewExpression(call)) && !worksOnValues(call.Expression())
	}
	if isForwardedThroughReflect(value, parent) {
		return true
	}
	if !ast.IsCallExpression(parent) || !ast.IsPropertyAccessExpression(parent.Expression()) || parent.Expression().Name().Text() != "apply" {
		return false
	}
	passed := tsx.Arguments(parent)
	return len(passed) == 2 && passed[1] == value && !worksOnValues(parent.Expression().Expression())
}

func worksOnValues(callee *ast.Node) bool {
	callee = sharedmisc.UnwrapExpression(callee)
	if ast.IsPropertyAccessExpression(callee) && collectingMethods[callee.Name().Text()] {
		return true
	}
	for ast.IsPropertyAccessExpression(callee) {
		callee = sharedmisc.UnwrapExpression(callee.Expression())
	}
	return ast.IsArrayLiteralExpression(callee) || (ast.IsIdentifier(callee) && valueBuiltins[callee.Text()])
}
