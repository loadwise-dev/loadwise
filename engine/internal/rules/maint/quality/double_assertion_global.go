package quality

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var globalObjectNames = jskit.SetOf("window", "globalThis", "global", "self")

// doubleAssertedValue is the value under both assertions of `value as unknown as Target`.
func doubleAssertedValue(node *ast.Node) *ast.Node {
	inner := typeSafetyHygieneUnwrapParentheses(node.Expression())
	return typeSafetyHygieneUnwrapParentheses(inner.Expression())
}

// castsGlobalObject accepts `globalThis as unknown as { cache?: Client }`: a property that a script or an earlier
// module load put on the global object has no type to narrow from, and the object itself always exists.
func castsGlobalObject(sourceFile *ast.SourceFile, assertion *ast.Node) bool {
	value := doubleAssertedValue(assertion)
	return ast.IsIdentifier(value) && globalObjectNames[value.Text()] && !declaresValue(sourceFile, value.Text())
}

// declaresValue reports whether the file gives the name its own value. `declare const self: ...` only types the global.
func declaresValue(sourceFile *ast.SourceFile, name string) bool {
	return maintanalysis.SearchNodes(sourceFile.AsNode(), func(node *ast.Node) model.WalkStep {
		if !bindsValue(node) || node.LoadFlags()&ast.NodeFlagsAmbient != 0 {
			return model.WalkStepContinue
		}
		binding := node.Name()
		if binding != nil && ast.IsIdentifier(binding) && binding.Text() == name && !receivesGlobal(node, name) {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}

// receivesGlobal accepts the parameter of `(window => { ... })(window)`, which holds the global object itself.
func receivesGlobal(parameter *ast.Node, name string) bool {
	if !ast.IsParameterDeclaration(parameter) {
		return false
	}
	call := coresyntaxast.ImmediateInvocation(parameter.Parent)
	if call == nil {
		return false
	}
	position := slices.Index(tsx.Parameters(parameter.Parent), parameter)
	arguments := tsx.Arguments(call)
	if position >= len(arguments) {
		return false
	}
	argument := sharedmisc.UnwrapExpression(arguments[position])
	return ast.IsIdentifier(argument) && argument.Text() == name
}

func bindsValue(node *ast.Node) bool {
	return ast.IsVariableDeclaration(node) || ast.IsParameterDeclaration(node) || ast.IsBindingElement(node) ||
		ast.IsFunctionDeclaration(node) || ast.IsClassDeclaration(node) ||
		ast.IsImportClause(node) || ast.IsImportSpecifier(node) || ast.IsNamespaceImport(node)
}
