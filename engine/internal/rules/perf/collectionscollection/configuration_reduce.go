// Port of lib/performance/collections/configuration-reduce.ts.
package collectionscollection

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func isPathMember(expression *ast.Node, name string, typeChecker *checker.Checker) bool {
	binding := coresyntaxast.ImportedMember(expression, typeChecker)
	return binding != nil && binding.Module == "path" && binding.Exported != nil && *binding.Exported == name
}

func configurationCallback(call *ast.Node) *ast.Node {
	args := tsx.Arguments(call)
	if len(args) == 0 {
		return nil
	}
	return collections.SyncCallback(tsx.Unreparse(args[0]))
}

func pathPrefixes(call, input *ast.Node, typeChecker *checker.Checker) bool {
	source := sharedmisc.SingleUseConstValue(input, typeChecker, nil)
	if source == nil || !coresyntaxast.IsMemberCall(source) {
		return false
	}
	split := source
	member := tsx.Unreparse(source.Expression())
	if member.Name().Text() == "filter" && collections.IsStandardArrayCall(source, typeChecker) {
		split = tsx.Unreparse(member.Expression())
	}
	if !coresyntaxast.IsMemberCall(split) || tsx.Unreparse(split.Expression()).Name().Text() != "split" || len(tsx.Arguments(split)) != 1 {
		return false
	}
	if name, _ := collections.StandardInterface(split, typeChecker); name != "String" || !isPathMember(tsx.Unreparse(tsx.Arguments(split)[0]), "sep", typeChecker) {
		return false
	}
	callback := configurationCallback(call)
	if callback == nil || len(tsx.Parameters(callback)) < 2 {
		return false
	}
	parameters := tsx.Parameters(callback)
	prefixes, segment := parameters[0].Name(), parameters[1].Name()
	if prefixes == nil || !ast.IsIdentifier(prefixes) || segment == nil || !ast.IsIdentifier(segment) {
		return false
	}
	body := ast.SkipOuterExpressions(callback.Body(), ast.OEKAll)
	if !ast.IsArrayLiteralExpression(body) {
		return false
	}
	for _, element := range body.Elements() {
		element = tsx.Unreparse(element)
		if !ast.IsCallExpression(element) || !isPathMember(tsx.Unreparse(element.Expression()), "join", typeChecker) || len(coresyntaxast.ReferencesOf(prefixes, element, typeChecker)) == 0 {
			continue
		}
		for _, arg := range tsx.Arguments(element) {
			arg = tsx.Unreparse(arg)
			if ast.IsIdentifier(arg) && arg.Text() == segment.Text() {
				return true
			}
		}
	}
	return false
}

func smallDefault(input *ast.Node, typeChecker *checker.Checker) bool {
	options := tsx.Unreparse(input.Expression())
	if !ast.IsPropertyAccessExpression(options) || tsx.Unreparse(options.Expression()).Kind != ast.KindThisKeyword || options.Name().Text() != "options" {
		return false
	}
	owner := tsx.FindAncestor(input, ast.IsClassDeclaration)
	if owner == nil {
		return false
	}
	var defaults *ast.Node
	for _, member := range owner.Members() {
		if ast.IsGetAccessorDeclaration(member) && ast.IsIdentifier(member.Name()) && member.Name().Text() == "defaultOptions" {
			defaults = member
			break
		}
	}
	if defaults == nil || defaults.Body() == nil || len(tsx.Statements(defaults.Body())) != 1 {
		return false
	}
	result := tsx.Statements(defaults.Body())[0]
	if !ast.IsReturnStatement(result) {
		return false
	}
	object := tsx.Unreparse(result.Expression())
	if object == nil || !ast.IsObjectLiteralExpression(object) || slices.ContainsFunc(object.Properties(), ast.IsSpreadAssignment) {
		return false
	}
	for _, field := range object.Properties() {
		if field.Name() == nil || !ast.IsIdentifier(field.Name()) || field.Name().Text() != input.Name().Text() {
			continue
		}
		if !ast.IsPropertyAssignment(field) {
			return false
		}
		list := tsx.Unreparse(field.Initializer())
		if ast.IsIdentifier(list) {
			list = sharedmisc.ConstInitializer(list, typeChecker)
		}
		return list != nil && ast.IsArrayLiteralExpression(list) && len(list.Elements()) <= collections.SmallLiteralLimit && !slices.ContainsFunc(list.Elements(), ast.IsSpreadElement)
	}
	return false
}

var shortcutModifiers = jsre.MustCompile("^(?:(?:Shift|Cmd|Ctrl|Alt|Mod|Meta)[+-])+$", "i")

func shortcutMap(call, input *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(input) || !smallDefault(input, typeChecker) {
		return false
	}
	callback := configurationCallback(call)
	if callback == nil || len(tsx.Parameters(callback)) < 2 {
		return false
	}
	key := tsx.Parameters(callback)[1].Name()
	if key == nil || !ast.IsIdentifier(key) {
		return false
	}
	result := ast.SkipOuterExpressions(callback.Body(), ast.OEKAll)
	if !ast.IsObjectLiteralExpression(result) {
		return false
	}
	for _, field := range result.Properties() {
		if !ast.IsPropertyAssignment(field) || !ast.IsComputedPropertyName(field.Name()) {
			continue
		}
		template := tsx.Unreparse(field.Name().Expression())
		if !ast.IsTemplateExpression(template) {
			continue
		}
		expression := template.AsTemplateExpression()
		if len(expression.TemplateSpans.Nodes) != 1 || !shortcutModifiers.Test(expression.Head.Text()) {
			continue
		}
		value := tsx.Unreparse(expression.TemplateSpans.Nodes[0].Expression())
		if ast.IsIdentifier(value) && value.Text() == key.Text() {
			return true
		}
	}
	return false
}

func menuSeparators(call *ast.Node, typeChecker *checker.Checker) bool {
	callback := configurationCallback(call)
	if callback == nil || len(tsx.Parameters(callback)) < 2 {
		return false
	}
	item := tsx.Parameters(callback)[1].Name()
	body := tsx.Unreparse(callback.Body())
	if item == nil || !ast.IsIdentifier(item) || !ast.IsBlock(body) {
		return false
	}
	statements := tsx.Statements(body)
	if len(statements) == 0 || !ast.IsIfStatement(statements[0]) {
		return false
	}
	condition := tsx.Unreparse(statements[0].Expression())
	if !ast.IsBinaryExpression(condition) || condition.AsBinaryExpression().OperatorToken.Kind != ast.KindAmpersandAmpersandToken {
		return false
	}
	check := tsx.Unreparse(condition.AsBinaryExpression().Left)
	previous := tsx.Unreparse(condition.AsBinaryExpression().Right)
	isSeparator := func(comparison *ast.Node) bool {
		if !ast.IsBinaryExpression(comparison) || comparison.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken {
			return false
		}
		right := tsx.Unreparse(comparison.AsBinaryExpression().Right)
		return ast.IsStringLiteral(right) && right.Text() == "separator"
	}
	if !isSeparator(previous) || !isSeparator(check) {
		return false
	}
	left := tsx.Unreparse(check.AsBinaryExpression().Left)
	if !ast.IsPropertyAccessExpression(left) || left.Name().Text() != "name" {
		return false
	}
	receiver := tsx.Unreparse(left.Expression())
	if !ast.IsIdentifier(receiver) || receiver.Text() != item.Text() {
		return false
	}
	descriptor := typeChecker.GetTypeAtLocation(item)
	for _, name := range []string{"icon", "title", "name", "shortcut"} {
		if typeChecker.GetPropertyOfType(descriptor, name) == nil {
			return false
		}
	}
	return true
}

var pluginGetterName = jsre.MustCompile("Plugins$", "i")

// A plugin getter flattens the lists exposed by registered extensions. Check
// the element contract as well as the key so ordinary list getters stay actionable.
func extensionPlugins(call, input *ast.Node, typeChecker *checker.Checker) bool {
	if !coresyntaxast.IsMemberCall(input) {
		return false
	}
	member := tsx.Unreparse(input.Expression())
	if member.Name().Text() != "filter" || !collections.IsStandardArrayCall(input, typeChecker) {
		return false
	}
	source := tsx.Unreparse(member.Expression())
	if !ast.IsPropertyAccessExpression(source) || tsx.Unreparse(source.Expression()).Kind != ast.KindThisKeyword {
		return false
	}
	getter := tsx.FindAncestor(call, ast.IsFunctionLike)
	if getter == nil || !ast.IsGetAccessorDeclaration(getter) || !ast.IsIdentifier(getter.Name()) || !pluginGetterName.Test(getter.Name().Text()) {
		return false
	}
	callback := configurationCallback(call)
	if callback == nil || len(tsx.Parameters(callback)) < 2 {
		return false
	}
	item := tsx.Parameters(callback)[1]
	if !ast.IsObjectBindingPattern(item.Name()) || len(item.Name().Elements()) != 1 {
		return false
	}
	field := item.Name().Elements()[0].AsBindingElement()
	key := getter.Name().Text()
	if field.PropertyName != nil || field.DotDotDotToken != nil || field.Name() == nil || !ast.IsIdentifier(field.Name()) || field.Name().Text() != key {
		return false
	}
	extension := typeChecker.GetTypeAtLocation(item)
	for _, name := range []string{"name", "plugins", "defaultOptions", key} {
		if typeChecker.GetPropertyOfType(extension, name) == nil {
			return false
		}
	}
	result := ast.SkipOuterExpressions(callback.Body(), ast.OEKAll)
	if !ast.IsArrayLiteralExpression(result) || len(result.Elements()) != 2 {
		return false
	}
	for _, element := range result.Elements() {
		if ast.IsSpreadElement(element) {
			value := tsx.Unreparse(element.Expression())
			if ast.IsIdentifier(value) && value.Text() == key {
				return true
			}
		}
	}
	return false
}

func fromRegisteredExtensions(input *ast.Node, typeChecker *checker.Checker) bool {
	source := input
	for coresyntaxast.IsMemberCall(source) {
		member := tsx.Unreparse(source.Expression())
		method := member.Name().Text()
		if (method != "map" && method != "filter") || !collections.IsStandardArrayCall(source, typeChecker) {
			break
		}
		source = tsx.Unreparse(member.Expression())
	}
	if !ast.IsPropertyAccessExpression(source) || tsx.Unreparse(source.Expression()).Kind != ast.KindThisKeyword || source.Name().Text() != "extensions" {
		return false
	}
	property := astkit.ValueDeclaration(source.Name(), typeChecker)
	if property == nil || !ast.IsPropertyDeclaration(property) {
		return false
	}
	declared := tsx.DeclaredType(property)
	if declared == nil || !ast.IsArrayTypeNode(declared) {
		return false
	}
	element := declared.AsArrayTypeNode().ElementType
	if !ast.IsTypeReferenceNode(element) {
		return false
	}
	typeName := element.AsTypeReferenceNode().TypeName
	return ast.IsIdentifier(typeName) && strings.HasSuffix(typeName.Text(), "Extension")
}

func editorRegistrations(call, input *ast.Node, typeChecker *checker.Checker) bool {
	owner := tsx.FindAncestor(call, ast.IsFunctionLike)
	if owner == nil || (!ast.IsMethodDeclaration(owner) && !ast.IsGetAccessorDeclaration(owner)) || !ast.IsIdentifier(owner.Name()) {
		return false
	}
	callback := configurationCallback(call)
	if callback == nil {
		return false
	}
	array := tsx.Unreparse(callback.Body())
	if ast.IsBlock(array) {
		statements := tsx.Statements(array)
		if len(statements) == 0 {
			return false
		}
		array = statements[len(statements)-1]
	}
	if ast.IsReturnStatement(array) {
		array = tsx.Unreparse(array.Expression())
	}
	if array == nil || !ast.IsArrayLiteralExpression(array) || len(array.Elements()) != 2 || !ast.IsSpreadElement(array.Elements()[0]) || !ast.IsSpreadElement(array.Elements()[1]) {
		return false
	}
	if owner.Name().Text() == "plugins" {
		return ast.IsGetAccessorDeclaration(owner) && fromRegisteredExtensions(input, typeChecker)
	}
	if owner.Name().Text() != "inputRules" || !ast.IsArrayLiteralExpression(input) || len(input.Elements()) == 0 {
		return false
	}
	for _, element := range input.Elements() {
		if !ast.IsSpreadElement(element) {
			return false
		}
		value := tsx.Unreparse(element.Expression())
		if !ast.IsIdentifier(value) {
			return false
		}
		group := sharedmisc.SingleUseConstValue(value, typeChecker, nil)
		if group == nil || !coresyntaxast.IsMemberCall(group) || tsx.Unreparse(group.Expression()).Name().Text() != "map" || !fromRegisteredExtensions(group, typeChecker) {
			return false
		}
	}
	return true
}

// A workflow's named option rows describe one node. The item index passed
// to getNodeParameter is not the number of rows in its configuration.
func workflowOptions(call, input *ast.Node, typeChecker *checker.Checker) bool {
	list := ast.SkipOuterExpressions(input, ast.OEKAll)
	name := list
	if ast.IsBinaryExpression(list) && list.AsBinaryExpression().OperatorToken.Kind == ast.KindBarBarToken {
		right := tsx.Unreparse(list.AsBinaryExpression().Right)
		if ast.IsArrayLiteralExpression(right) && len(right.Elements()) == 0 {
			name = tsx.Unreparse(list.AsBinaryExpression().Left)
		}
	}
	if !ast.IsIdentifier(name) {
		return false
	}
	binding := astkit.ValueDeclaration(name, typeChecker)
	if binding == nil || !ast.IsBindingElement(binding) || !ast.IsObjectBindingPattern(tsx.Parent(binding)) {
		return false
	}
	declaration := tsx.Parent(tsx.Parent(binding))
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil || !coresyntaxast.IsConstDeclaration(declaration) {
		return false
	}
	parameter := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	if ast.IsPropertyAccessExpression(parameter) && ast.IsIdentifier(tsx.Unreparse(parameter.Expression())) {
		parameter = sharedmisc.ConstInitializer(tsx.Unreparse(parameter.Expression()), typeChecker)
	}
	if parameter == nil || !coresyntaxast.IsMemberCall(parameter) || tsx.Unreparse(parameter.Expression()).Name().Text() != "getNodeParameter" {
		return false
	}
	arguments := tsx.Arguments(parameter)
	if len(arguments) < 3 {
		return false
	}
	option, fallback := tsx.Unreparse(arguments[0]), tsx.Unreparse(arguments[2])
	if !ast.IsStringLiteral(option) || (option.Text() != "options" && option.Text() != "headerParametersUi") || !ast.IsObjectLiteralExpression(fallback) || len(fallback.Properties()) != 0 {
		return false
	}
	callback := configurationCallback(call)
	if callback == nil || len(tsx.Parameters(callback)) < 2 || ast.IsBlock(callback.Body()) || !ast.IsObjectLiteralExpression(ast.SkipOuterExpressions(callback.Body(), ast.OEKAll)) {
		return false
	}
	row := typeChecker.GetTypeAtLocation(tsx.Parameters(callback)[1])
	if typeChecker.GetPropertyOfType(row, "name") == nil || typeChecker.GetPropertyOfType(row, "value") == nil {
		return false
	}
	for _, statement := range tsx.Statements(ast.GetSourceFileOfNode(input).AsNode()) {
		if !ast.IsImportDeclaration(statement) {
			continue
		}
		module := statement.AsImportDeclaration().ModuleSpecifier
		if ast.IsStringLiteral(module) && module.Text() == "n8n-workflow" {
			return true
		}
	}
	return false
}

func configurationReduceReason(call, input *ast.Node, typeChecker *checker.Checker) string {
	if workflowOptions(call, input, typeChecker) {
		return "Builds a map from options on one workflow node. Review large or dynamically generated option lists."
	}
	if pathPrefixes(call, input, typeChecker) {
		return "Builds prefixes of one filesystem path. The cost grows with path depth. Review unusually deep or untrusted paths."
	}
	if shortcutMap(call, input, typeChecker) {
		return "Registers keyboard shortcuts for a short default option list. Review overrides that supply many bindings."
	}
	if menuSeparators(call, typeChecker) {
		return "Filters separators in a menu of shortcut descriptors. Review menus generated from large runtime lists."
	}
	if extensionPlugins(call, input, typeChecker) || editorRegistrations(call, input, typeChecker) {
		return "Aggregates plugin lists from registered extensions. Review large or frequently recomputed registries."
	}
	return metadataProjectionReason(call, input, typeChecker)
}
