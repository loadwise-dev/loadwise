package frontendfrontend

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// vueSetupReason: Vue remounts a component type that a render function creates anew, but it calls `setup` only once for
// each instance, so a component declared there keeps its identity.
func vueSetupReason(outer functionNode) string {
	argument := outer
	if member := outer.Parent; ast.IsPropertyAssignment(member) && ast.IsIdentifier(member.Name()) && member.Name().Text() == "setup" {
		argument = member.Parent
	}
	call := argument.Parent
	if call == nil || !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) || call.Expression().Text() != "defineComponent" ||
		call.Arguments()[0] != argument {
		return ""
	}
	return "Vue runs `setup` once for each component instance, so this component is not declared again on each render."
}
