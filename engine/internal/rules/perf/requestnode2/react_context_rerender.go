package requestnode2

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var routerModules = []string{"next/navigation", "react-router", "react-router-dom"}

// A provider around its caller's children re-renders only itself and the context consumers when its own
// state changes. State the value never reads therefore updates every consumer for nothing. A value with a
// single field is left alone: it is usually a narrow handle with very few consumers.
func rerendersWithoutValueChange(node, owner, value *ast.Node, context *rule.Context) bool {
	if !ast.IsJsxOpeningElement(node) || !ast.IsObjectLiteralExpression(value) || !hasSeveralFields(value) {
		return false
	}
	parameters := tsx.Parameters(owner)
	body := owner.Body()
	if len(parameters) == 0 || !ast.IsObjectBindingPattern(parameters[0].Name()) || body == nil || !ast.IsBlock(body) {
		return false
	}
	if !passesChildren(tsx.Parent(node).AsJsxElement().Children.Nodes, parameters[0].Name(), context) {
		return false
	}
	read := namesReadByValue(value, body)
	for _, statement := range body.Statements() {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if declaresUnreadRenderTrigger(declaration, body, read, context) {
				return true
			}
		}
	}
	return false
}

func hasSeveralFields(value *ast.Node) bool {
	properties := value.Properties()
	return len(properties) > 1 || (len(properties) == 1 && ast.IsSpreadAssignment(properties[0]))
}

// declaresUnreadRenderTrigger accepts React state that is also set somewhere, a status flag returned by
// another hook, and the router's current location. All change while the component is mounted; other hook
// results may be constant.
func declaresUnreadRenderTrigger(declaration, body *ast.Node, read map[string]bool, context *rule.Context) bool {
	initial := declaration.Initializer()
	if initial == nil {
		return false
	}
	call := sharedmisc.UnwrapExpression(initial)
	if !ast.IsCallExpression(call) || !isHookName(calledName(call.Expression())) {
		return false
	}
	name := declaration.Name()
	if react, imported := collections.ImportedName(call.Expression(), context.Checker, collections.REACT_MODULES); imported {
		if (react != "useState" && react != "useReducer") || !ast.IsArrayBindingPattern(name) {
			return false
		}
		elements := name.Elements()
		return len(elements) == 2 && unreadBinding(elements[0], read) && usedElsewhere(elements[1], body)
	}
	if ast.IsIdentifier(name) {
		return !read[name.Text()] && (isStatusFlag(name, context) || readsLocation(call, context))
	}
	if !ast.IsObjectBindingPattern(name) {
		return false
	}
	// A flag beside a binding the value reads usually flips in the render that delivers that binding.
	bound, _ := boundNames(name)
	if slices.ContainsFunc(bound, func(sibling string) bool { return read[sibling] }) {
		return false
	}
	for _, element := range name.Elements() {
		if unreadBinding(element, read) && isStatusFlag(element.Name(), context) {
			return true
		}
	}
	return false
}

func readsLocation(call *ast.Node, context *rule.Context) bool {
	hook, imported := collections.ImportedName(call.Expression(), context.Checker, routerModules)
	return imported && (hook == "useLocation" || hook == "usePathname" || hook == "useSearchParams")
}

// isStatusFlag needs the hook's declared type: a name alone does not show the flag ever changes.
func isStatusFlag(name *ast.Node, context *rule.Context) bool {
	typ := context.Checker.GetTypeAtLocation(name)
	return context.Checker.TypeToString(context.Checker.GetNonNullableType(typ)) == "boolean"
}

func isHookName(name *ast.Node) bool {
	if name == nil {
		return false
	}
	rest, found := strings.CutPrefix(name.Text(), "use")
	return found && rest != "" && rest[0] >= 'A' && rest[0] <= 'Z'
}

func unreadBinding(element *ast.Node, read map[string]bool) bool {
	return ast.IsBindingElement(element) && element.Name() != nil && ast.IsIdentifier(element.Name()) && !read[element.Name().Text()]
}

func usedElsewhere(element, body *ast.Node) bool {
	if !ast.IsBindingElement(element) || element.Name() == nil || !ast.IsIdentifier(element.Name()) {
		return false
	}
	binding := element.Name()
	var found bool
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if ast.IsIdentifier(node) && node != binding && node.Text() == binding.Text() {
			found = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	return found
}
