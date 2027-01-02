package requestnode2

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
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
	if !passesChildren(tsx.Parent(node).AsJsxElement().Children.Nodes, parameters[0].Name(), context) ||
		hasDynamicProviderKey(node, context) {
		return false
	}
	read := namesReadByValue(value, body)
	for _, statement := range body.Statements() {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if declaresRenderTrigger(declaration, body, value, read, context) {
				return true
			}
		}
	}
	return false
}

// A changed key remounts the consumers even if the provider value is memoized.
func hasDynamicProviderKey(node *ast.Node, context *rule.Context) bool {
	for _, attribute := range node.Attributes().Properties() {
		if ast.IsJsxSpreadAttribute(attribute) {
			object := sharedmisc.UnwrapExpression(attribute.Expression())
			if !ast.IsObjectLiteralExpression(object) {
				continue
			}
			options := coresyntaxast.EffectivePropertyOptions{Checker: context.Checker, GuardSpreadGetters: true}
			property, _ := coresyntaxast.EffectiveProperty(object, "key", &options, 0)
			if property == nil {
				continue
			}
			if !ast.IsPropertyAssignment(property) {
				return true
			}
			attribute = property
		} else if !ast.IsIdentifier(attribute.Name()) || attribute.Name().Text() != "key" {
			continue
		}
		value := attribute.Initializer()
		if value != nil && ast.IsJsxExpression(value) {
			value = value.Expression()
		}
		if value != nil {
			if _, literal := coresyntaxast.LiteralKey(sharedmisc.UnwrapExpression(value)); !literal {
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

// declaresRenderTrigger accepts React state that is also set somewhere, a status flag returned by
// another hook, and the router's current location. All change while the component is mounted; other hook
// results may be constant.
func declaresRenderTrigger(declaration, body, value *ast.Node, read map[string]bool, context *rule.Context) bool {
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
		if len(elements) != 2 {
			return false
		}
		if unreadBinding(elements[0], read) && usedElsewhere(elements[1], body) {
			return true
		}
		return react == "useState" && declaration.Parent.Flags&ast.NodeFlagsConst != 0 &&
			providesListSummary(value, call, elements, context)
	}
	if ast.IsIdentifier(name) {
		if !read[name.Text()] {
			return isStatusFlag(name, context) || readsLocation(call, context)
		}
		return readsLocation(call, context) && refreshesAfterNavigation(name, body, value, context)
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

// A passive effect cannot refresh state until the navigation render has committed.
// Ordinary input tracing also follows the effect's calls, including the later state update.
func refreshesAfterNavigation(location, body, value *ast.Node, context *rule.Context) bool {
	references := coresyntaxast.ReferencesOf(location, body, context.Checker)
	if len(references) != 1 {
		return false
	}
	dependencies := tsx.Parent(references[0])
	if ast.IsPropertyAccessExpression(dependencies) {
		dependencies = tsx.Parent(dependencies)
	}
	if !ast.IsArrayLiteralExpression(dependencies) || len(dependencies.Elements()) != 1 {
		return false
	}
	effect := tsx.Parent(dependencies)
	if !ast.IsCallExpression(effect) || len(tsx.Arguments(effect)) != 2 || tsx.Arguments(effect)[1] != dependencies ||
		!ast.IsExpressionStatement(tsx.Parent(effect)) || tsx.Parent(tsx.Parent(effect)) != body {
		return false
	}
	hook, imported := collections.ImportedName(effect.Expression(), context.Checker, collections.REACT_MODULES)
	if !imported || hook != "useEffect" {
		return false
	}
	for _, property := range value.Properties() {
		var field *ast.Node
		switch {
		case ast.IsShorthandPropertyAssignment(property):
			field = property.Name()
		case ast.IsPropertyAssignment(property) && ast.IsIdentifier(property.Name()):
			field = property.Initializer()
		default:
			return false
		}
		if !ast.IsIdentifier(field) || !stateOrStableCallback(field, body, context) {
			return false
		}
	}
	return true
}

func stateOrStableCallback(field, body *ast.Node, context *rule.Context) bool {
	symbol := sharedmisc.SymbolOf(field, context.Checker)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	tuple := ast.IsBindingElement(declaration)
	if tuple {
		pattern := tsx.Parent(declaration)
		if !ast.IsArrayBindingPattern(pattern) || len(pattern.Elements()) != 2 ||
			declaration.Initializer() != nil || declaration.AsBindingElement().DotDotDotToken != nil {
			return false
		}
		declaration = tsx.Parent(pattern)
	}
	if !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 ||
		tsx.Parent(tsx.Parent(tsx.Parent(declaration))) != body || declaration.Initializer() == nil {
		return false
	}
	call := sharedmisc.UnwrapExpression(declaration.Initializer())
	if !ast.IsCallExpression(call) {
		return false
	}
	hook, imported := collections.ImportedName(call.Expression(), context.Checker, collections.REACT_MODULES)
	return imported && ((tuple && hook == "useState") || (!tuple && hook == "useCallback" && stableCallback(call)))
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
