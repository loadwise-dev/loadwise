package requestnode2

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A wrapper receives an opaque subtree from its caller. Rebuilding the
// value forces a context update even when every forwarded input is unchanged.
func forwardsContextProps(node, target, owner, value *ast.Node, context *rule.Context) bool {
	if !ast.IsJsxOpeningElement(node) || !ast.IsObjectLiteralExpression(value) || !ast.IsIdentifier(target) {
		return false
	}
	element := tsx.Parent(node)
	returned := tsx.Parent(sharedmisc.OutermostExpression(element))
	if returned != owner && !ast.IsReturnStatement(returned) {
		return false
	}
	parameters := tsx.Parameters(owner)
	if len(parameters) == 0 || !ast.IsObjectBindingPattern(parameters[0].Name()) {
		return false
	}
	props := parameters[0].Name()
	declaration := owner
	var forwardRef bool
	if ast.IsArrowFunction(owner) || ast.IsFunctionExpression(owner) {
		callback := sharedmisc.OutermostExpression(owner)
		variable := tsx.Parent(callback)
		if ast.IsCallExpression(variable) && len(tsx.Arguments(variable)) == 1 && tsx.Arguments(variable)[0] == callback {
			name, imported := collections.ImportedName(variable.Expression(), context.Checker, collections.REACT_MODULES)
			if !imported || name != "forwardRef" {
				return false
			}
			forwardRef = true
			variable = tsx.Parent(sharedmisc.OutermostExpression(variable))
		}
		if !ast.IsVariableDeclaration(variable) {
			return false
		}
		declaration = tsx.Parent(tsx.Parent(variable))
	}
	children := element.AsJsxElement().Children.Nodes
	if forwardRef {
		if !slices.ContainsFunc(children, func(child *ast.Node) bool { return spreadsChildren(child, props, context) }) {
			return false
		}
	} else if !tsx.HasModifier(declaration, ast.KindExportKeyword) || !passesChildren(children, props, context) {
		return false
	}
	// A type alias can precede the same-named React context in the symbol's
	// declarations. Only the runtime binding establishes the factory.
	binding := astkit.ValueDeclaration(target, context.Checker)
	if binding == nil || !ast.IsVariableDeclaration(binding) || binding.Parent.Flags&ast.NodeFlagsConst == 0 || binding.Initializer() == nil {
		return false
	}
	factory := sharedmisc.UnwrapExpression(binding.Initializer())
	if !ast.IsCallExpression(factory) {
		return false
	}
	name, imported := collections.ImportedName(factory.Expression(), context.Checker, collections.REACT_MODULES)
	return imported && name == "createContext" && forwardedContextFields(value, props, context)
}

// Follow JSX children only. Attributes and render callbacks can hold arbitrary
// expressions that never render the caller's subtree.
func passesChildren(children []*ast.Node, props *ast.Node, context *rule.Context) bool {
	for _, child := range children {
		switch {
		case ast.IsJsxExpression(child):
			if child.Expression() != nil && contextProp(sharedmisc.UnwrapExpression(child.Expression()), props, context) == "children" {
				return true
			}
		case ast.IsJsxElement(child):
			if passesChildren(child.AsJsxElement().Children.Nodes, props, context) {
				return true
			}
		case ast.IsJsxFragment(child):
			if passesChildren(child.AsJsxFragment().Children.Nodes, props, context) {
				return true
			}
		}
	}
	return false
}

// A final rest spread on a host div forwards children only if destructuring
// didn't remove them. Computed property names make the exclusion uncertain.
func spreadsChildren(child, props *ast.Node, context *rule.Context) bool {
	if !ast.IsJsxSelfClosingElement(child) || !ast.IsIdentifier(child.TagName()) || child.TagName().Text() != "div" {
		return false
	}
	attributes := child.Attributes().Properties()
	if len(attributes) == 0 || !ast.IsJsxSpreadAttribute(attributes[len(attributes)-1]) {
		return false
	}
	rest := sharedmisc.UnwrapExpression(attributes[len(attributes)-1].Expression())
	if !ast.IsIdentifier(rest) {
		return false
	}
	for _, binding := range props.Elements() {
		if !ast.IsBindingElement(binding) || !ast.IsIdentifier(binding.Name()) {
			return false
		}
		if binding.AsBindingElement().DotDotDotToken != nil {
			symbol := sharedmisc.SymbolOf(rest, context.Checker)
			return symbol != nil && symbol.ValueDeclaration == binding
		}
		key := binding.PropertyName()
		if key == nil {
			key = binding.Name()
		}
		if !ast.IsIdentifier(key) || key.Text() == "children" {
			return false
		}
	}
	return false
}

func contextProp(expression, props *ast.Node, context *rule.Context) string {
	if !ast.IsIdentifier(expression) {
		return ""
	}
	symbol := sharedmisc.SymbolOf(expression, context.Checker)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return ""
	}
	binding := symbol.ValueDeclaration
	if !ast.IsBindingElement(binding) || tsx.Parent(binding) != props || binding.AsBindingElement().DotDotDotToken != nil {
		return ""
	}
	// Destructured parameters remain writable. A replacement or a field write
	// can make the provider value change independently of the incoming props.
	owner := tsx.Parent(tsx.Parent(props))
	writes := collections.WrittenBindings(owner, context.Checker)
	if writes.Reassigned.Has(symbol) || writes.Mutated.Has(symbol) {
		return ""
	}
	if initial := binding.Initializer(); initial != nil && !primitiveContextValue(initial) {
		return ""
	}
	if key := binding.PropertyName(); key != nil {
		if ast.IsIdentifier(key) {
			return key.Text()
		}
		return ""
	}
	return expression.Text()
}

func primitiveContextValue(expression *ast.Node) bool {
	switch expression.Kind {
	case ast.KindStringLiteral, ast.KindNumericLiteral, ast.KindTrueKeyword, ast.KindFalseKeyword, ast.KindNullKeyword:
		return true
	}
	return false
}

func forwardedContextFields(value, props *ast.Node, context *rule.Context) bool {
	for _, property := range value.Properties() {
		var field *ast.Node
		switch {
		case ast.IsShorthandPropertyAssignment(property):
			field = property.Name()
		case ast.IsPropertyAssignment(property) && ast.IsIdentifier(property.Name()):
			field = sharedmisc.UnwrapExpression(property.Initializer())
		default:
			return false
		}
		// Boolean negation and coercion preserve stability without invoking
		// user-defined conversions. Verify the operand just like a direct prop.
		for ast.IsPrefixUnaryExpression(field) && field.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
			field = sharedmisc.UnwrapExpression(field.AsPrefixUnaryExpression().Operand)
		}
		if primitiveContextValue(field) || defaultedContextProp(field, props, context) || forwardedSettings(field, props, context) {
			continue
		}
		if !ast.IsIdentifier(field) {
			return false
		}
		if contextProp(field, props, context) != "" {
			continue
		}
		initial := sharedmisc.ConstInitializer(field, context.Checker)
		if initial == nil || !ast.IsCallExpression(initial) {
			return false
		}
		name, imported := collections.ImportedName(initial.Expression(), context.Checker, collections.REACT_MODULES)
		if !imported || (name != "useId" && !(name == "useCallback" && stableCallback(initial))) {
			return false
		}
	}
	return true
}

// A primitive default preserves a prop's identity. For a nested option,
// require a declared data property rather than a getter or an unknown lookup.
func defaultedContextProp(field, props *ast.Node, context *rule.Context) bool {
	if !ast.IsBinaryExpression(field) {
		return false
	}
	choice := field.AsBinaryExpression()
	if choice.OperatorToken.Kind != ast.KindQuestionQuestionToken || !primitiveContextValue(sharedmisc.UnwrapExpression(choice.Right)) {
		return false
	}
	input := sharedmisc.UnwrapExpression(choice.Left)
	if ast.IsIdentifier(input) {
		return contextProp(input, props, context) != ""
	}
	if !ast.IsPropertyAccessExpression(input) || contextProp(sharedmisc.UnwrapExpression(input.Expression()), props, context) == "" {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(input.Name())
	if symbol == nil || len(symbol.Declarations) != 1 {
		return false
	}
	property := symbol.Declarations[0]
	if !ast.IsPropertySignatureDeclaration(property) || property.Type() == nil {
		return false
	}
	switch property.Type().Kind {
	case ast.KindBooleanKeyword, ast.KindNumberKeyword, ast.KindStringKeyword:
		return true
	}
	return false
}

// A nested options literal can be built inside the same memo as its wrapper
// when all fields simply forward props with defaults.
func forwardedSettings(field, props *ast.Node, context *rule.Context) bool {
	if !ast.IsObjectLiteralExpression(field) || len(field.Properties()) == 0 {
		return false
	}
	for _, setting := range field.Properties() {
		if !ast.IsPropertyAssignment(setting) || !ast.IsIdentifier(setting.Name()) ||
			!defaultedContextProp(sharedmisc.UnwrapExpression(setting.Initializer()), props, context) {
			return false
		}
	}
	return true
}

// With no dependencies React returns the same callback across ordinary renders.
// A variable, spread or nonempty dependency list needs separate stability proof.
func stableCallback(call *ast.Node) bool {
	args := tsx.Arguments(call)
	if len(args) != 2 {
		return false
	}
	callback := sharedmisc.UnwrapExpression(args[0])
	dependencies := sharedmisc.UnwrapExpression(args[1])
	return (ast.IsArrowFunction(callback) || ast.IsFunctionExpression(callback)) &&
		ast.IsArrayLiteralExpression(dependencies) && len(dependencies.Elements()) == 0
}
