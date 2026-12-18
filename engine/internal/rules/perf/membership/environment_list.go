package membership

import (
	"regexp"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/callsyntax"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var settingKeyPattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
var configServicePattern = regexp.MustCompile(`Config(?:uration)?Service$`)

// settingRead is settingRead: a typed configuration service can read settings from a deployment store as well as
// process.env.
func settingRead(context *rule.Context, value *ast.Node) bool {
	if value.Kind != ast.KindCallExpression || len(tsx.Arguments(value)) != 1 {
		return false
	}
	getter := value.Expression()
	key := tsx.Arguments(value)[0]
	if getter.Kind != ast.KindPropertyAccessExpression ||
		getter.Name().Text() != "get" ||
		getter.Expression().Kind != ast.KindIdentifier ||
		!ast.IsStringLiteralLike(key) ||
		!settingKeyPattern.MatchString(key.Text()) {
		return false
	}
	parameter := valueDeclarationAt(context, getter.Expression())
	if parameter == nil || parameter.Kind != ast.KindParameter || parameter.Type() == nil || parameter.Type().Kind != ast.KindTypeReference {
		return false
	}
	reference := parameter.Type().AsTypeReferenceNode()
	configType := parameter.Type()
	if context.NodeText(reference.TypeName) == "Pick" {
		configType = nil
		if reference.TypeArguments != nil && len(reference.TypeArguments.Nodes) > 0 {
			configType = reference.TypeArguments.Nodes[0]
		}
	}
	return configType != nil &&
		configType.Kind == ast.KindTypeReference &&
		configServicePattern.MatchString(context.NodeText(configType.AsTypeReferenceNode().TypeName))
}

// comparisonOnly is comparisonOnly: settings can be compared with a previous snapshot before the parsed list is
// cached.
func comparisonOnly(context *rule.Context, reference *ast.Node) bool {
	call := reference.Parent
	if call.Kind != ast.KindCallExpression || call.Expression().Kind != ast.KindIdentifier {
		return false
	}
	predicate := constInitializer(context, call.Expression())
	if predicate == nil || predicate.Kind != ast.KindArrowFunction {
		return false
	}
	parameter := parameterNameAt(predicate, indexOfNode(tsx.Arguments(call), reference))
	if parameter == nil || parameter.Kind != ast.KindIdentifier {
		return false
	}
	uses := referencesOf(context, parameter, predicate.Body())
	if len(uses) == 0 {
		return false
	}
	for _, use := range uses {
		parent := use.Parent
		if parent.Kind != ast.KindPropertyAccessExpression ||
			parent.Parent.Kind != ast.KindBinaryExpression ||
			parent.Parent.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken {
			return false
		}
	}
	return true
}

// indexOfNode is `nodes.indexOf(node)`: -1 when the node is absent.
func indexOfNode(nodes []*ast.Node, node *ast.Node) int {
	for index, candidate := range nodes {
		if candidate == node {
			return index
		}
	}
	return -1
}

// parameterNameAt is `function.parameters[index]?.name`.
func parameterNameAt(function *ast.Node, index int) *ast.Node {
	parameters := function.Parameters()
	if index < 0 || index >= len(parameters) {
		return nil
	}
	return parameters[index].Name()
}

// soleArgument is soleArgument.
func soleArgument(context *rule.Context, helper *ast.Node) *ast.Node {
	declaration := helper.Parent
	if declaration.Kind != ast.KindVariableDeclaration ||
		declaration.Name().Kind != ast.KindIdentifier ||
		declaration.Parent.Flags&ast.NodeFlagsConst == 0 ||
		ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0 {
		return nil
	}
	uses := referencesOf(context, declaration.Name(), ast.GetSourceFileOfNode(helper).AsNode())
	if len(uses) != 1 || uses[0].Parent.Kind != ast.KindCallExpression || uses[0].Parent.Expression() != uses[0] {
		return nil
	}
	arguments := tsx.Arguments(uses[0].Parent)
	if len(arguments) == 1 && arguments[0].Kind == ast.KindIdentifier {
		return arguments[0]
	}
	return nil
}

// settingsObject is settingsObject.
func settingsObject(context *rule.Context, argument *ast.Node, name string) bool {
	properties := constInitializer(context, argument)
	if properties == nil ||
		properties.Kind != ast.KindObjectLiteralExpression ||
		properties.Parent.Kind != ast.KindVariableDeclaration ||
		properties.Parent.Name().Kind != ast.KindIdentifier {
		return false
	}
	members := properties.AsObjectLiteralExpression().Properties.Nodes
	if !hasPropertyNamed(members, name) {
		return false
	}
	owner := enclosingFunction(properties)
	if enclosingFunction(argument) != owner {
		return false
	}
	for _, property := range members {
		if property.Kind != ast.KindPropertyAssignment ||
			property.Name().Kind != ast.KindIdentifier ||
			!settingRead(context, property.Initializer()) {
			return false
		}
	}
	for _, use := range referencesOf(context, properties.Parent.Name(), ast.GetSourceFileOfNode(argument).AsNode()) {
		// A nested function declared later can run before the parser is called.
		if !((use.Pos() >= argument.Pos() && enclosingFunction(use) == owner) || comparisonOnly(context, use)) {
			return false
		}
	}
	return true
}

// hasPropertyNamed is the `some` over the properties of settingsObject: an assignment whose identifier name is
// `name`.
func hasPropertyNamed(properties []*ast.Node, name string) bool {
	for _, property := range properties {
		if property.Kind == ast.KindPropertyAssignment && property.Name().Kind == ast.KindIdentifier && property.Name().Text() == name {
			return true
		}
	}
	return false
}

// localSetting is localSetting.
func localSetting(context *rule.Context, input *ast.Node) bool {
	if input.Kind != ast.KindIdentifier {
		return false
	}
	binding := valueDeclarationAt(context, input)
	if binding == nil || binding.Kind != ast.KindBindingElement {
		return false
	}
	element := binding.AsBindingElement()
	if element.Initializer != nil ||
		element.DotDotDotToken != nil ||
		binding.Parent.Kind != ast.KindObjectBindingPattern ||
		binding.Name().Kind != ast.KindIdentifier {
		return false
	}
	parameter := binding.Parent.Parent
	if parameter.Kind != ast.KindParameter || parameter.Parent.Kind != ast.KindArrowFunction || len(parameter.Parent.Parameters()) != 1 {
		return false
	}
	if len(referencesOf(context, binding.Name(), parameter.Parent.Body())) != 1 {
		return false
	}
	name := binding.Name()
	if element.PropertyName != nil {
		name = element.PropertyName
	}
	argument := soleArgument(context, parameter.Parent)
	return argument != nil && name.Kind == ast.KindIdentifier && settingsObject(context, argument, name.Text())
}

// isEmptyString is isEmptyString.
func isEmptyString(value *ast.Node) bool {
	return ast.IsStringLiteralLike(value) && value.Text() == ""
}

// isEnvironmentRead is isEnvironmentRead.
func isEnvironmentRead(context *rule.Context, value *ast.Node) bool {
	if value.Kind == ast.KindBinaryExpression && isFallbackOperator(value.AsBinaryExpression().OperatorToken.Kind) {
		binary := value.AsBinaryExpression()
		if !isEmptyString(callsyntax.SkipOuterExpressions(binary.Right)) {
			return false
		}
		value = callsyntax.SkipOuterExpressions(binary.Left)
	}
	field, isField := memberAccess(value)
	if !isField {
		return false
	}
	env, isEnv := memberAccess(field.receiver)
	return isEnv && env.name == "env" && isUnshadowedGlobal(context, env.receiver, "process")
}

// readsEnvironment is readsEnvironment: a local reader may select between environment keys, with an empty default.
// One other return source is enough to keep the normal data-dependent warning.
func readsEnvironment(context *rule.Context, expression *ast.Node) bool {
	value := expression
	if expression.Kind == ast.KindIdentifier {
		value = constInitializer(context, expression)
	}
	if value == nil {
		return localSetting(context, expression)
	}
	if settingRead(context, value) {
		return true
	}
	if value.Kind != ast.KindCallExpression {
		return isEnvironmentRead(context, value)
	}
	if len(tsx.Arguments(value)) > 0 || value.Expression().Kind != ast.KindIdentifier {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(value.Expression())
	var function *ast.Node
	if symbol != nil {
		function = symbol.ValueDeclaration
	}
	if function == nil ||
		function.Kind != ast.KindFunctionDeclaration ||
		function.Body() == nil ||
		len(function.Parameters()) > 0 ||
		ast.GetSourceFileOfNode(function) != ast.GetSourceFileOfNode(value) ||
		mayChange(context, symbol, ast.GetSourceFileOfNode(function).AsNode()) {
		return false
	}
	readsKey := false
	var invalidReturn func(node *ast.Node) bool
	invalidReturn = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		if node.Kind != ast.KindReturnStatement {
			return tsx.ForEachChildUntil(node, invalidReturn)
		}
		if node.Expression() == nil {
			return true
		}
		result := callsyntax.SkipOuterExpressions(node.Expression())
		if isEmptyString(result) {
			return false
		}
		source := result
		if result.Kind == ast.KindIdentifier {
			source = constInitializer(context, result)
		}
		if source == nil || !isEnvironmentRead(context, source) {
			return true
		}
		readsKey = true
		return false
	}
	return !invalidReturn(function.Body()) && readsKey
}

// listInitializer is listInitializer: spreading a parsed array into another array does not expose the original for
// mutation.
func listInitializer(context *rule.Context, receiver *ast.Node) *ast.Node {
	value := singleUseConstValue(context, receiver, map[*ast.Node]bool{})
	if value != nil || receiver.Kind != ast.KindIdentifier {
		return value
	}
	initializer := constInitializer(context, receiver)
	if initializer == nil ||
		initializer.Kind != ast.KindCallExpression ||
		initializer.Parent.Kind != ast.KindVariableDeclaration ||
		initializer.Parent.Name().Kind != ast.KindIdentifier ||
		ast.GetCombinedModifierFlags(initializer.Parent)&ast.ModifierFlagsExport != 0 {
		return nil
	}
	for _, use := range referencesOf(context, initializer.Parent.Name(), ast.GetSourceFileOfNode(receiver).AsNode()) {
		if use != receiver && !(use.Parent.Kind == ast.KindSpreadElement && use.Parent.Parent.Kind == ast.KindArrayLiteralExpression) {
			return nil
		}
	}
	return initializer
}

// isEnvironmentList is isEnvironmentList: environment lists can be large. Keep the advisory and distinguish their
// configuration-dependent size from a list parsed from request or stored data.
func isEnvironmentList(context *rule.Context, receiver *ast.Node) bool {
	value := listInitializer(context, receiver)
	for depth := 0; value != nil && depth < maxBoundDepth; depth++ {
		if value.Kind != ast.KindCallExpression || value.Expression().Kind != ast.KindPropertyAccessExpression {
			return false
		}
		method := value.Expression().Name().Text()
		input := callsyntax.SkipOuterExpressions(value.Expression().Expression())
		if method == "split" {
			arguments := tsx.Arguments(value)
			return len(arguments) > 0 &&
				ast.IsStringLiteralLike(arguments[0]) &&
				len(arguments[0].Text()) > 0 &&
				standardInterface(context, value) == "String" &&
				readsEnvironment(context, input)
		}
		if (method != "map" && method != "filter") || !isStandardArrayCall(context, value) {
			return false
		}
		value = input
	}
	return false
}
