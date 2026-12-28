package corerules

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// preferredOptions is the object that holds the web preferences of the window. An application often sets the position
// or the title bar on a named options object before it creates the window, which leaves those preferences as written.
func (window openingWindow) preferredOptions() *ast.Node {
	options := window.options
	if options == nil || !ast.IsIdentifier(options) {
		return options
	}
	names := window.script.names
	values := names.valuesOf(options)
	if len(values) != 1 || values[0].Kind != ast.KindObjectLiteralExpression || !names.keepsPreferences(options) {
		return options
	}
	return values[0]
}

// keepsPreferences is false when any use of the options object could replace its web preferences: a mention of them, a
// computed property, or a call that gets the whole object.
func (names *scriptNames) keepsPreferences(options *ast.Node) bool {
	object, _ := names.lookup(options)
	scope := object.scope
	if scope == nil {
		scope = ast.GetSourceFileOfNode(options).AsNode()
	}
	keeps := true
	walkNodes(scope, func(node *ast.Node) {
		if !ast.IsIdentifier(node) || node.Text() != object.name || leavesPreferences(node) {
			return
		}
		if used, _ := names.lookup(node); used == object {
			keeps = false
		}
	})
	return keeps
}

func leavesPreferences(use *ast.Node) bool {
	parent := use.Parent
	switch parent.Kind {
	case ast.KindVariableDeclaration:
		return parent.Name() == use
	case ast.KindPropertyAccessExpression:
		// The name of a property of something else is no use of the object.
		return parent.Name() == use || parent.Name().Text() != "webPreferences"
	case ast.KindPropertyAssignment:
		return parent.Name() == use
	case ast.KindNewExpression:
		return windowClasses[dottedName(tsx.SkipParentheses(parent.AsNewExpression().Expression))]
	}
	return false
}
