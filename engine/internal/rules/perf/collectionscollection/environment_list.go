// Port of lib/performance/collections/environment-list.ts.
package collectionscollection

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var settingKeyPattern = jsre.MustCompile(`^[A-Z][A-Z0-9_]*$`, "")
var configServicePattern = jsre.MustCompile(`Config(?:uration)?Service$`, "")

// A typed configuration service can read settings from a deployment store as well as
// process.env.
func settingRead(context *rule.Context, value *ast.Node) bool {
	if value.Kind != ast.KindCallExpression || len(tsx.Arguments(value)) != 1 {
		return false
	}
	getter := tsx.Unreparse(value.Expression())
	key := tsx.Unreparse(tsx.Arguments(value)[0])
	if getter.Kind != ast.KindPropertyAccessExpression ||
		getter.Name().Text() != "get" ||
		tsx.Unreparse(getter.Expression()).Kind != ast.KindIdentifier ||
		!ast.IsStringLiteralLike(key) ||
		!settingKeyPattern.Test(key.Text()) {
		return false
	}
	parameter := astkit.ValueDeclaration(tsx.Unreparse(getter.Expression()), context.Checker)
	if parameter == nil || parameter.Kind != ast.KindParameter || tsx.DeclaredType(parameter) == nil || tsx.DeclaredType(parameter).Kind != ast.KindTypeReference {
		return false
	}
	reference := tsx.DeclaredType(parameter).AsTypeReferenceNode()
	configType := tsx.DeclaredType(parameter)
	if context.NodeText(reference.TypeName) == "Pick" {
		configType = nil
		if reference.TypeArguments != nil && len(reference.TypeArguments.Nodes) > 0 {
			configType = reference.TypeArguments.Nodes[0]
		}
	}
	return configType != nil &&
		configType.Kind == ast.KindTypeReference &&
		configServicePattern.Test(context.NodeText(configType.AsTypeReferenceNode().TypeName))
}

// Settings can be compared with a previous snapshot before the parsed list is
// cached.
func comparisonOnly(context *rule.Context, reference *ast.Node) bool {
	call := tsx.Parent(reference)
	if call.Kind != ast.KindCallExpression || tsx.Unreparse(call.Expression()).Kind != ast.KindIdentifier {
		return false
	}
	predicate := sharedmisc.ConstInitializer(tsx.Unreparse(call.Expression()), context.Checker)
	if predicate == nil || predicate.Kind != ast.KindArrowFunction {
		return false
	}
	parameter := parameterNameAt(predicate, slices.IndexFunc(tsx.Arguments(call), func(argument *ast.Node) bool { return tsx.Unreparse(argument) == reference }))
	if parameter == nil || parameter.Kind != ast.KindIdentifier {
		return false
	}
	uses := coresyntaxast.ReferencesOf(parameter, tsx.Unreparse(predicate.Body()), context.Checker)
	if len(uses) == 0 {
		return false
	}
	for _, use := range uses {
		parent := tsx.Parent(use)
		if parent.Kind != ast.KindPropertyAccessExpression ||
			tsx.Parent(parent).Kind != ast.KindBinaryExpression ||
			tsx.Parent(parent).AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken {
			return false
		}
	}
	return true
}

// parameterNameAt is `function.parameters[index]?.name`.
func parameterNameAt(function *ast.Node, index int) *ast.Node {
	parameters := tsx.Parameters(function)
	if index < 0 || index >= len(parameters) {
		return nil
	}
	return parameters[index].Name()
}

func soleArgument(context *rule.Context, helper *ast.Node) *ast.Node {
	declaration := tsx.Parent(helper)
	if declaration.Kind != ast.KindVariableDeclaration ||
		declaration.Name().Kind != ast.KindIdentifier ||
		tsx.Parent(declaration).Flags&ast.NodeFlagsConst == 0 ||
		ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0 {
		return nil
	}
	uses := coresyntaxast.ReferencesOf(declaration.Name(), ast.GetSourceFileOfNode(helper).AsNode(), context.Checker)
	if len(uses) != 1 || tsx.Parent(uses[0]).Kind != ast.KindCallExpression || tsx.Unreparse(tsx.Parent(uses[0]).Expression()) != uses[0] {
		return nil
	}
	arguments := tsx.Arguments(tsx.Parent(uses[0]))
	if len(arguments) == 1 && tsx.Unreparse(arguments[0]).Kind == ast.KindIdentifier {
		return tsx.Unreparse(arguments[0])
	}
	return nil
}

func settingsObject(context *rule.Context, argument *ast.Node, name string) bool {
	properties := sharedmisc.ConstInitializer(argument, context.Checker)
	if properties == nil ||
		properties.Kind != ast.KindObjectLiteralExpression ||
		tsx.Parent(properties).Kind != ast.KindVariableDeclaration ||
		tsx.Parent(properties).Name().Kind != ast.KindIdentifier {
		return false
	}
	members := properties.AsObjectLiteralExpression().Properties.Nodes
	if !hasPropertyNamed(members, name) {
		return false
	}
	owner := coresyntaxast.EnclosingFunction(properties)
	if coresyntaxast.EnclosingFunction(argument) != owner {
		return false
	}
	for _, property := range members {
		if property.Kind != ast.KindPropertyAssignment ||
			property.Name().Kind != ast.KindIdentifier ||
			!settingRead(context, tsx.Unreparse(property.Initializer())) {
			return false
		}
	}
	for _, use := range coresyntaxast.ReferencesOf(tsx.Parent(properties).Name(), ast.GetSourceFileOfNode(argument).AsNode(), context.Checker) {
		// A nested function declared later can run before the parser is called.
		if !((use.Pos() >= argument.Pos() && coresyntaxast.EnclosingFunction(use) == owner) || comparisonOnly(context, use)) {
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

func localSetting(context *rule.Context, input *ast.Node) bool {
	if input.Kind != ast.KindIdentifier {
		return false
	}
	binding := astkit.ValueDeclaration(input, context.Checker)
	if binding == nil || binding.Kind != ast.KindBindingElement {
		return false
	}
	element := binding.AsBindingElement()
	if element.Initializer != nil ||
		element.DotDotDotToken != nil ||
		tsx.Parent(binding).Kind != ast.KindObjectBindingPattern ||
		binding.Name().Kind != ast.KindIdentifier {
		return false
	}
	parameter := tsx.Parent(tsx.Parent(binding))
	if parameter.Kind != ast.KindParameter || tsx.Parent(parameter).Kind != ast.KindArrowFunction || len(tsx.Parameters(tsx.Parent(parameter))) != 1 {
		return false
	}
	if len(coresyntaxast.ReferencesOf(binding.Name(), tsx.Unreparse(tsx.Parent(parameter).Body()), context.Checker)) != 1 {
		return false
	}
	name := binding.Name()
	if element.PropertyName != nil {
		name = element.PropertyName
	}
	argument := soleArgument(context, tsx.Parent(parameter))
	return argument != nil && name.Kind == ast.KindIdentifier && settingsObject(context, argument, name.Text())
}

func isEnvironmentRead(context *rule.Context, value *ast.Node) bool {
	if value.Kind == ast.KindBinaryExpression && collections.FallbackOperators.Has(value.AsBinaryExpression().OperatorToken.Kind) {
		binary := value.AsBinaryExpression()
		if !isEmptyString(callsyntax.SkipOuterExpressions(binary.Right)) {
			return false
		}
		value = callsyntax.SkipOuterExpressions(binary.Left)
	}
	field, isField := coresyntaxast.MemberAccess(value)
	if !isField {
		return false
	}
	env, isEnv := coresyntaxast.MemberAccess(field.Receiver)
	return isEnv && env.Name == "env" && coresyntaxast.IsUnshadowedGlobal(env.Receiver, "process", context.Checker)
}

func isEmptyString(value *ast.Node) bool {
	return ast.IsStringLiteralLike(value) && value.Text() == ""
}

// A local reader may select between environment keys, with an empty default.
// One other return source is enough to keep the normal data-dependent warning.
func readsEnvironment(context *rule.Context, expression *ast.Node) bool {
	value := expression
	if expression.Kind == ast.KindIdentifier {
		value = sharedmisc.ConstInitializer(expression, context.Checker)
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
	if len(tsx.Arguments(value)) > 0 || tsx.Unreparse(value.Expression()).Kind != ast.KindIdentifier {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(tsx.Unreparse(value.Expression()))
	var function *ast.Node
	if symbol != nil {
		function = symbol.ValueDeclaration
	}
	if function == nil ||
		function.Kind != ast.KindFunctionDeclaration ||
		function.Body() == nil ||
		len(tsx.Parameters(function)) > 0 ||
		ast.GetSourceFileOfNode(function) != ast.GetSourceFileOfNode(value) ||
		collections.MayChange(symbol, ast.GetSourceFileOfNode(function).AsNode(), context.Checker) {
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
			source = sharedmisc.ConstInitializer(result, context.Checker)
		}
		if source == nil || !isEnvironmentRead(context, source) {
			return true
		}
		readsKey = true
		return false
	}
	return !invalidReturn(function.Body()) && readsKey
}

// Spreading a parsed array into another array does not expose the original for
// mutation.
func listInitializer(context *rule.Context, receiver *ast.Node) *ast.Node {
	value := sharedmisc.SingleUseConstValue(receiver, context.Checker, jskit.NewSet[*ast.Node]())
	if value != nil || receiver.Kind != ast.KindIdentifier {
		return value
	}
	initializer := sharedmisc.ConstInitializer(receiver, context.Checker)
	if initializer == nil ||
		initializer.Kind != ast.KindCallExpression ||
		tsx.Parent(initializer).Kind != ast.KindVariableDeclaration ||
		tsx.Parent(initializer).Name().Kind != ast.KindIdentifier ||
		ast.GetCombinedModifierFlags(tsx.Parent(initializer))&ast.ModifierFlagsExport != 0 {
		return nil
	}
	for _, use := range coresyntaxast.ReferencesOf(tsx.Parent(initializer).Name(), ast.GetSourceFileOfNode(receiver).AsNode(), context.Checker) {
		if use != receiver && !(tsx.Parent(use).Kind == ast.KindSpreadElement && tsx.Parent(tsx.Parent(use)).Kind == ast.KindArrayLiteralExpression) {
			return nil
		}
	}
	return initializer
}

// Environment lists can be large. Keep the advisory and distinguish their
// configuration-dependent size from a list parsed from request or stored data.
func isEnvironmentList(context *rule.Context, receiver *ast.Node) bool {
	value := listInitializer(context, receiver)
	for depth := 0; value != nil && depth < collections.MaxBoundDepth; depth++ {
		if value.Kind != ast.KindCallExpression || tsx.Unreparse(value.Expression()).Kind != ast.KindPropertyAccessExpression {
			return false
		}
		method := tsx.Unreparse(value.Expression()).Name().Text()
		input := callsyntax.SkipOuterExpressions(tsx.Unreparse(value.Expression()).Expression())
		if method == "split" {
			arguments := tsx.Arguments(value)
			if len(arguments) == 0 {
				return false
			}
			separator := tsx.Unreparse(arguments[0])
			if !ast.IsStringLiteralLike(separator) || separator.Text() == "" {
				return false
			}
			name, _ := collections.StandardInterface(value, context.Checker)
			return name == "String" && readsEnvironment(context, input)
		}
		if (method != "map" && method != "filter") || !collections.IsStandardArrayCall(value, context.Checker) {
			return false
		}
		value = input
	}
	return false
}
