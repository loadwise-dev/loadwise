package corerules

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// helperReceives reads `setText(button, label)` calls of a function that writes its argument into the element it is
// handed, where `button` is the lookup of this element's id.
func (query *scriptWriteQuery) helperReceives(write nameWrite) bool {
	id, _ := template.StaticAttributeText(query.element, "id")
	receiver := ast.SkipOuterExpressions(write.target, ast.OEKAll)
	if id == "" || !ast.IsIdentifier(receiver) || !ast.IsIdentifier(write.value) {
		return false
	}
	parameter := declarationOf(receiver)
	if parameter == nil || !ast.IsParameterDeclaration(parameter) {
		return false
	}
	function := parameter.Parent
	name := functionName(function)
	parameters := function.Parameters()
	elementAt := slices.Index(parameters, parameter)
	textAt := slices.IndexFunc(parameters, func(candidate *ast.Node) bool { return isUseOf(write.value, candidate) })
	// Another function of the name, or another element or text in the parameter, breaks the link to the call.
	reassigned := query.reading.reassigned
	if name == "" || textAt < 0 || !query.reading.isConstant(name) || reassigned[receiver.Text()] || reassigned[write.value.Text()] {
		return false
	}
	return slices.ContainsFunc(query.usesOf(function, name), func(use *ast.Node) bool {
		if !ast.IsCallExpression(use.Parent) || use.Parent.AsCallExpression().Expression != use {
			return false
		}
		arguments := use.Parent.AsCallExpression().Arguments.Nodes
		if len(arguments) <= max(elementAt, textAt) || !mayHoldText(arguments[textAt]) || passesBy(arguments[textAt]) {
			return false
		}
		target, known := query.reader.target(arguments[elementAt], 0)
		return known && target.loop == nil && target.selector == "#"+id && !inPassingCode(use) && query.isStarted(use)
	})
}
