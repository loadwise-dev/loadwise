// Port of lib/performance/collections/metadata-reduce.ts.
package collectionscollection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const schemaReason = "Combines field declarations for one schema. Review the copy cost if schemas are generated from data or contain many fields."
const configurationReason = "Builds a map from declared configuration entries. Review the copy cost if the configuration is large or grows with runtime data."

func metadataDeclaration(symbol *ast.Symbol) *ast.Node {
	if symbol == nil {
		return nil
	}
	return symbol.ValueDeclaration
}

func metadataExpression(node *ast.Node) *ast.Node {
	return tsx.Unreparse(node.Expression())
}

func metadataFirstArgument(call *ast.Node) *ast.Node {
	return tsx.Unreparse(core.FirstOrNil(tsx.Arguments(call)))
}

func arrayElement(typ *checker.Type, typeChecker *checker.Checker) *checker.Type {
	if typeChecker.IsArrayType(typ) {
		return core.FirstOrNil(typeChecker.GetTypeArguments(typ))
	}
	return nil
}

func hasFields(typ *checker.Type, typeChecker *checker.Checker, fields ...string) bool {
	for _, field := range fields {
		if typeChecker.GetPropertyOfType(typ, field) == nil {
			return false
		}
	}
	return true
}

// A nested schema declares its own fields, relations and children of the same type.
func nestedFields(input *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(input) {
		return false
	}
	element := arrayElement(typeChecker.GetTypeAtLocation(input), typeChecker)
	if element == nil || !hasFields(element, typeChecker, "columns", "relations", "propertyName", "propertyPath") {
		return false
	}
	children := metadataDeclaration(typeChecker.GetPropertyOfType(element, input.Name().Text()))
	if children == nil || !ast.IsPropertyDeclaration(children) {
		return false
	}
	nested := arrayElement(typeChecker.GetTypeAtLocation(children), typeChecker)
	fieldType := element.Symbol()
	return fieldType != nil && nested != nil && nested.Symbol() == fieldType &&
		hasFields(typeChecker.GetTypeAtLocation(metadataExpression(input)), typeChecker, "columns", "relations")
}

// The constraint accepts either a declared list of names or a selector callback.
func localFieldSelection(paths *ast.Node, typeChecker *checker.Checker) bool {
	condition := tsx.FindAncestor(paths, ast.IsIfStatement)
	if condition == nil {
		return false
	}
	guard := metadataExpression(condition)
	if !ast.IsPropertyAccessExpression(guard) || metadataExpression(guard).Kind != ast.KindThisKeyword {
		return false
	}
	declaration := astkit.ValueDeclaration(paths, typeChecker)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) ||
		tsx.FindAncestor(declaration, ast.IsBlock) != condition.AsIfStatement().ThenStatement {
		return false
	}
	initial := tsx.Unreparse(declaration.Initializer())
	if initial == nil || !ast.IsArrayLiteralExpression(initial) || len(initial.Elements()) != 0 {
		return false
	}
	path := arrayElement(typeChecker.GetTypeAtLocation(paths), typeChecker)
	if path == nil || path.Flags()&checker.TypeFlagsString == 0 {
		return false
	}
	choices := collections.TypeParts(typeChecker.GetTypeAtLocation(guard))
	for _, choice := range choices {
		if len(typeChecker.GetCallSignatures(choice)) == 0 {
			continue
		}
		for _, alternative := range choices {
			if element := arrayElement(alternative, typeChecker); element != nil && element.Flags() == checker.TypeFlagsString {
				return true
			}
		}
		return false
	}
	return false
}

// A composite constraint expands its local list of property paths into its own column descriptors.
func constraintColumns(input *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(input) || !ast.IsPropertyAccessExpression(metadataExpression(input)) {
		return false
	}
	method := metadataExpression(input)
	paths := metadataExpression(method)
	if method.Name().Text() != "map" || !ast.IsIdentifier(paths) {
		return false
	}
	reduce := tsx.Parent(tsx.Parent(input))
	assignment := tsx.Parent(reduce)
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	left := tsx.Unreparse(assignment.AsBinaryExpression().Left)
	if !ast.IsPropertyAccessExpression(left) || metadataExpression(left).Kind != ast.KindThisKeyword || left.Name().Text() != "columns" {
		return false
	}
	if !localFieldSelection(paths, typeChecker) {
		return false
	}
	group := arrayElement(typeChecker.GetTypeAtLocation(input), typeChecker)
	if group == nil {
		return false
	}
	column := arrayElement(group, typeChecker)
	return column != nil && hasFields(column, typeChecker, "propertyName", "propertyPath", "databaseName") &&
		hasFields(typeChecker.GetTypeAtLocation(metadataExpression(left)), typeChecker, "target", "columns")
}

// Field definitions are discriminated by type and can themselves contain groups and tabs.
func layoutFields(input *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsPropertyAccessExpression(input) && input.Name().Text() == "tabs" {
		if !hasFields(typeChecker.GetTypeAtLocation(metadataExpression(input)), typeChecker, "type", "admin", "tabs") {
			return false
		}
		return core.Every(collections.TypeParts(typeChecker.GetTypeAtLocation(input)), func(list *checker.Type) bool {
			tab := arrayElement(list, typeChecker)
			return tab != nil && hasFields(tab, typeChecker, "fields", "admin")
		})
	}
	if !ast.IsIdentifier(input) {
		return false
	}
	item := arrayElement(typeChecker.GetTypeAtLocation(input), typeChecker)
	if item == nil || !item.IsUnion() || !hasFields(item, typeChecker, "type", "admin") {
		return false
	}
	variants := collections.TypeParts(item)
	return core.Some(variants, func(part *checker.Type) bool { return typeChecker.GetPropertyOfType(part, "fields") != nil }) &&
		core.Some(variants, func(part *checker.Type) bool { return typeChecker.GetPropertyOfType(part, "tabs") != nil })
}

func attributeDefinition(typ *checker.Type, typeChecker *checker.Checker) bool {
	if !typ.IsUnion() || !hasFields(typ, typeChecker, "type", "writable", "visible") {
		return false
	}
	variants := collections.TypeParts(typ)
	return core.Some(variants, func(part *checker.Type) bool { return typeChecker.GetPropertyOfType(part, "relation") != nil }) &&
		core.Some(variants, func(part *checker.Type) bool { return typeChecker.GetPropertyOfType(part, "component") != nil })
}

func layoutDictionary(fields *ast.Node, item *checker.Type, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(fields) || !hasFields(item, typeChecker, "edit", "list") {
		return false
	}
	owner := typeChecker.GetTypeAtLocation(metadataExpression(fields))
	layouts := metadataDeclaration(typeChecker.GetPropertyOfType(owner, "layouts"))
	return layouts != nil && typeChecker.GetPropertyOfType(owner, "settings") != nil &&
		hasFields(typeChecker.GetTypeAtLocation(layouts), typeChecker, "edit", "list")
}

// A polymorphic relationship declares its target types separately from the selected values.
func relationTargets(input *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(input) {
		return false
	}
	binding := astkit.ValueDeclaration(input, typeChecker)
	if binding == nil || !ast.IsBindingElement(binding) || !ast.IsObjectBindingPattern(tsx.Parent(binding)) {
		return false
	}
	key := binding.AsBindingElement().PropertyName
	if key == nil {
		key = binding.Name()
	}
	parameter := tsx.Parent(tsx.Parent(binding))
	if !ast.IsIdentifier(key) || key.Text() != "relationTo" || !ast.IsParameterDeclaration(parameter) {
		return false
	}
	owner := typeChecker.GetTypeAtLocation(parameter)
	if !owner.IsUnion() || !hasFields(owner, typeChecker, "hasMany", "value") {
		return false
	}
	element := arrayElement(typeChecker.GetTypeAtLocation(input), typeChecker)
	return element != nil && element.Flags() == checker.TypeFlagsString
}

func configuredNames(input *ast.Node, typeChecker *checker.Checker) bool {
	list := input
	if ast.IsBinaryExpression(input) {
		binary := input.AsBinaryExpression()
		right := tsx.Unreparse(binary.Right)
		if collections.FallbackOperators.Has(binary.OperatorToken.Kind) && ast.IsArrayLiteralExpression(right) && len(right.Elements()) == 0 {
			list = ast.SkipOuterExpressions(tsx.Unreparse(binary.Left), ast.OEKAll)
		}
	}
	if !ast.IsPropertyAccessExpression(list) {
		return false
	}
	name := list.Name().Text()
	if name != "localeCodes" && name != "components" {
		return false
	}
	element := arrayElement(typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(list)), typeChecker)
	if element == nil || !coresyntaxast.HasBitFlag(element.Flags(), checker.TypeFlagsStringLike) {
		return false
	}
	owner := typeChecker.GetTypeAtLocation(metadataExpression(list))
	if name == "localeCodes" {
		return hasFields(owner, typeChecker, "locales", "defaultLocale")
	}
	return hasFields(owner, typeChecker, "type", "required", "writable", "visible", "configurable")
}

// A router registry accepts either a route declaration or a factory for that same declaration.
func routerRegistry(entry *checker.Type, typeChecker *checker.Checker) bool {
	if !entry.IsUnion() {
		return false
	}
	alternatives := collections.TypeParts(entry)
	router := core.Find(alternatives, func(part *checker.Type) bool { return hasFields(part, typeChecker, "routes", "prefix", "type") })
	if router == nil || router.Symbol() == nil || len(alternatives) != 2 {
		return false
	}
	factory := core.Find(alternatives, func(part *checker.Type) bool { return part != router })
	if factory == nil {
		return false
	}
	signatures := typeChecker.GetCallSignatures(factory)
	return len(signatures) == 1 && typeChecker.GetReturnTypeOfSignature(signatures[0]).Symbol() == router.Symbol()
}

// Plugins can enable an entry with true or supply per-entry options. Require
// the result to be declared as the same option key on a configuration type.
func pluginOptions(input, fields *ast.Node, entry *checker.Type, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(fields) || !entry.IsUnion() {
		return false
	}
	reduce := tsx.Parent(tsx.Parent(input))
	declaration := tsx.Parent(reduce)
	if !ast.IsVariableDeclaration(declaration) || tsx.Unreparse(declaration.Initializer()) != reduce {
		return false
	}
	declared := tsx.DeclaredType(declaration)
	if declared == nil || !ast.IsIndexedAccessTypeNode(declared) {
		return false
	}
	key := declared.AsIndexedAccessTypeNode().IndexType
	if !ast.IsLiteralTypeNode(key) || !ast.IsStringLiteral(key.AsLiteralTypeNode().Literal) || key.AsLiteralTypeNode().Literal.Text() != fields.Name().Text() {
		return false
	}
	alternatives := collections.TypeParts(typeChecker.GetNonNullableType(entry))
	return len(alternatives) == 2 &&
		core.Some(alternatives, func(part *checker.Type) bool {
			return coresyntaxast.HasBitFlag(part.Flags(), checker.TypeFlagsBooleanLiteral)
		}) &&
		core.Some(alternatives, func(part *checker.Type) bool {
			return coresyntaxast.HasBitFlag(part.Flags(), checker.TypeFlagsObject) || coresyntaxast.HasBitFlag(part.Flags(), checker.TypeFlagsIntersection)
		}) && hasFields(typeChecker.GetTypeAtLocation(metadataExpression(fields)), typeChecker, "config", "enabled")
}

// Only treat a generated member list as metadata when its sole use constructs one TypeScript type.
func typeLiteralMembers(input *ast.Node, typeChecker *checker.Checker) bool {
	reduce := tsx.Parent(tsx.Parent(input))
	declaration := tsx.Parent(reduce)
	if !ast.IsVariableDeclaration(declaration) || tsx.Unreparse(declaration.Initializer()) != reduce || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	uses := coresyntaxast.ReferencesOf(declaration.Name(), ast.GetSourceFileOfNode(input).AsNode(), typeChecker)
	if len(uses) != 1 {
		return false
	}
	call := tsx.Parent(uses[0])
	if !ast.IsCallExpression(call) || metadataFirstArgument(call) != uses[0] {
		return false
	}
	method := metadataExpression(call)
	if !ast.IsPropertyAccessExpression(method) || method.Name().Text() != "createTypeLiteralNode" {
		return false
	}
	factory := coresyntaxast.ResolveImportedBinding(metadataExpression(method), typeChecker, nil)
	return factory != nil && factory.Module == "typescript" && factory.Exported != nil && *factory.Exported == "factory"
}

// A helper can erase the column type with Record<string, any> or string[].
// Require direct calls and no reassignment of the parameter.
func allLocalInputs(fields *ast.Node, typeChecker *checker.Checker, accepts func(*ast.Node) bool) bool {
	if !ast.IsIdentifier(fields) {
		return false
	}
	parameter := astkit.ValueDeclaration(fields, typeChecker)
	if parameter == nil || !ast.IsParameterDeclaration(parameter) || !ast.IsIdentifier(parameter.Name()) {
		return false
	}
	owner := tsx.Parent(parameter)
	if !ast.IsArrowFunction(owner) || len(tsx.Parameters(owner)) != 1 || parameter.Initializer() != nil ||
		parameter.AsParameterDeclaration().DotDotDotToken != nil {
		return false
	}
	if len(coresyntaxast.ReferencesOf(parameter.Name(), tsx.Unreparse(owner.Body()), typeChecker)) != 1 {
		return false
	}
	declaration := tsx.Parent(owner)
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) ||
		tsx.Parent(declaration).Flags&ast.NodeFlagsConst == 0 || !ast.IsExternalModule(ast.GetSourceFileOfNode(fields)) ||
		coresyntaxast.HasBitFlag(ast.GetCombinedModifierFlags(declaration), ast.ModifierFlagsExport) {
		return false
	}
	calls := coresyntaxast.ReferencesOf(declaration.Name(), ast.GetSourceFileOfNode(fields).AsNode(), typeChecker)
	return len(calls) > 0 && core.Every(calls, func(reference *ast.Node) bool {
		call := tsx.Parent(reference)
		if !ast.IsCallExpression(call) || metadataExpression(call) != reference {
			return false
		}
		argument := metadataFirstArgument(call)
		return argument != nil && accepts(argument)
	})
}

func modelIdentifiers(list *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(list) {
		return false
	}
	mapping := sharedmisc.ConstInitializer(list, typeChecker)
	if mapping == nil || !ast.IsCallExpression(mapping) || !ast.IsPropertyAccessExpression(metadataExpression(mapping)) ||
		metadataExpression(mapping).Name().Text() != "map" || !collections.IsStandardArrayCall(mapping, typeChecker) {
		return false
	}
	callback := collections.SyncCallback(metadataFirstArgument(mapping))
	if callback == nil {
		return false
	}
	body := tsx.Unreparse(callback.Body())
	if !ast.IsPropertyAccessExpression(body) || body.Name().Text() != "uid" {
		return false
	}
	model := metadataExpression(body)
	parameters := tsx.Parameters(callback)
	if len(parameters) == 0 || !ast.IsIdentifier(model) || astkit.ValueDeclaration(model, typeChecker) != parameters[0] {
		return false
	}
	if !hasFields(typeChecker.GetTypeAtLocation(model), typeChecker, "attributes", "indexes", "foreignKeys") {
		return false
	}
	block := tsx.FindAncestor(mapping, ast.IsBlock)
	return block != nil && !collections.WrittenBindings(block, typeChecker).Aliases.Has(list.Text()) &&
		!collections.MayChange(typeChecker.GetSymbolAtLocation(list), block, typeChecker)
}

// A list may be initialized empty and populated with optional literal names.
// Only direct conditional pushes are safe, never loops, callbacks or aliases.
func literalNames(list *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(list) {
		return false
	}
	initial := sharedmisc.ConstInitializer(list, typeChecker)
	if initial == nil || !ast.IsArrayLiteralExpression(initial) || len(initial.Elements()) != 0 {
		return false
	}
	block := tsx.FindAncestor(initial, ast.IsBlock)
	if block == nil || !ast.IsBlock(block) {
		return false
	}
	owner := tsx.FindAncestor(initial, ast.IsFunctionLike)
	if tsx.FindAncestor(list, ast.IsBlock) != block || tsx.FindAncestor(list, ast.IsFunctionLike) != owner {
		return false
	}
	references := coresyntaxast.ReferencesOf(list, block, typeChecker)
	var uses []*ast.Node
	for _, use := range references {
		if tsx.FindAncestor(use, ast.IsFunctionLike) != owner {
			return false
		}
		if use.Pos() >= initial.End() && use.Pos() < list.Pos() {
			uses = append(uses, use)
		}
	}
	return len(uses) <= collections.SmallLiteralLimit && core.Every(uses, func(use *ast.Node) bool {
		method := tsx.Parent(use)
		if !ast.IsPropertyAccessExpression(method) || metadataExpression(method) != use || method.Name().Text() != "push" {
			return false
		}
		call := tsx.Parent(method)
		if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 1 || !ast.IsStringLiteralLike(metadataFirstArgument(call)) {
			return false
		}
		branch := tsx.Parent(tsx.Parent(call))
		return ast.IsExpressionStatement(tsx.Parent(call)) && ast.IsBlock(branch) &&
			ast.IsIfStatement(tsx.Parent(branch)) && tsx.Parent(tsx.Parent(branch)) == block
	})
}

func modelNameGroups(input *ast.Node, typeChecker *checker.Checker) bool {
	element := arrayElement(typeChecker.GetTypeAtLocation(input), typeChecker)
	if element == nil || element.Flags() != checker.TypeFlagsString {
		return false
	}
	hasModels := false
	return allLocalInputs(input, typeChecker, func(argument *ast.Node) bool {
		if !ast.IsArrayLiteralExpression(argument) {
			return literalNames(argument, typeChecker)
		}
		hasModels = true
		return len(argument.Elements()) > 0 && core.Every(argument.Elements(), func(item *ast.Node) bool {
			item = tsx.Unreparse(item)
			return ast.IsSpreadElement(item) && modelIdentifiers(metadataExpression(item), typeChecker)
		})
	}) && hasModels
}

func literalMembers(typ *checker.Type) ([]*ast.Node, bool) {
	symbol := typ.Symbol()
	if symbol == nil || len(symbol.Declarations) == 0 || !ast.IsTypeLiteralNode(symbol.Declarations[0]) {
		return nil, false
	}
	return symbol.Declarations[0].Members(), true
}

// The spread can select any registry branch, including an indexed subgroup.
// Require one shared group type with no deeper registries hidden under it.
func sharedFactoryGroup(registry *checker.Type, section, slot string, typeChecker *checker.Checker) *checker.Type {
	members, ok := literalMembers(registry)
	if !ok || typeChecker.GetPropertyOfType(registry, section) != nil {
		return nil
	}
	var group *checker.Type
	for _, member := range members {
		if !ast.IsPropertySignatureDeclaration(member) || tsx.DeclaredType(member) == nil || member.QuestionToken() != nil {
			return nil
		}
		branch := typeChecker.GetTypeAtLocation(tsx.DeclaredType(member))
		entries, _ := literalMembers(branch)
		if len(entries) == 1 && ast.IsIndexSignatureDeclaration(entries[0]) && tsx.DeclaredType(entries[0]) != nil {
			branch = typeChecker.GetTypeAtLocation(tsx.DeclaredType(entries[0]))
		}
		if branch.Symbol() == nil || (group != nil && group.Symbol() != branch.Symbol()) {
			return nil
		}
		group = branch
	}
	if group == nil || typeChecker.GetPropertyOfType(group, slot) != nil {
		return nil
	}
	callbacks := func(typ *checker.Type) bool {
		element := arrayElement(typ, typeChecker)
		return element != nil && len(typeChecker.GetCallSignatures(element)) == 1
	}
	fields, ok := literalMembers(group)
	if !ok || !core.Every(fields, func(field *ast.Node) bool {
		if !ast.IsPropertySignatureDeclaration(field) || !ast.IsIdentifier(field.Name()) || tsx.DeclaredType(field) == nil {
			return false
		}
		typ := typeChecker.GetTypeAtLocation(tsx.DeclaredType(field))
		if field.Name().Text() != section {
			return callbacks(typ)
		}
		entries, ok := literalMembers(typ)
		return ok && core.Every(entries, func(entry *ast.Node) bool {
			return ast.IsPropertySignatureDeclaration(entry) && tsx.DeclaredType(entry) != nil && callbacks(typeChecker.GetTypeAtLocation(tsx.DeclaredType(entry)))
		})
	}) {
		return nil
	}
	return group
}

func registryGroup(registry *checker.Type, prefix *ast.Node, segments []*ast.Node, typeChecker *checker.Checker) *checker.Type {
	key := prefix
	if ast.IsSpreadElement(prefix) {
		branch := sharedmisc.SingleUseConstValue(metadataExpression(prefix), typeChecker, nil)
		if branch == nil {
			if len(segments) != 2 {
				return nil
			}
			section, slot := tsx.Unreparse(segments[0]), tsx.Unreparse(segments[1])
			if !ast.IsStringLiteral(section) || !ast.IsStringLiteral(slot) {
				return nil
			}
			element := arrayElement(typeChecker.GetTypeAtLocation(metadataExpression(prefix)), typeChecker)
			if element == nil || element.Flags() != checker.TypeFlagsString {
				return nil
			}
			return sharedFactoryGroup(registry, section.Text(), slot.Text(), typeChecker)
		}
		if !ast.IsArrayLiteralExpression(branch) || len(branch.Elements()) != 1 {
			return nil
		}
		key = tsx.Unreparse(branch.Elements()[0])
	}
	if !ast.IsStringLiteral(key) {
		return nil
	}
	property := metadataDeclaration(typeChecker.GetPropertyOfType(registry, key.Text()))
	if property == nil {
		return nil
	}
	return typeChecker.GetTypeAtLocation(property)
}

// A typed list of extension factories read from an instance's registry.
// A dynamically selected list of records lacks the factory signature.
func extensionFactories(source, input *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(source) || len(tsx.Arguments(source)) != 3 {
		return false
	}
	arguments := tsx.Arguments(source)
	registry, path, fallback := tsx.Unreparse(arguments[0]), tsx.Unreparse(arguments[1]), tsx.Unreparse(arguments[2])
	if !ast.IsPropertyAccessExpression(registry) || metadataExpression(registry).Kind != ast.KindThisKeyword ||
		!ast.IsArrayLiteralExpression(path) || !ast.IsArrayLiteralExpression(fallback) || len(fallback.Elements()) != 0 {
		return false
	}
	lookup := coresyntaxast.ResolveImportedBinding(metadataExpression(source), typeChecker, nil)
	if lookup == nil || lookup.Module != "lodash/get" || lookup.Exported == nil || *lookup.Exported != "default" {
		return false
	}
	factory := arrayElement(typeChecker.GetTypeAtLocation(input), typeChecker)
	if factory == nil {
		return false
	}
	signatures := typeChecker.GetCallSignatures(factory)
	if len(signatures) != 1 || !typeChecker.IsArrayType(typeChecker.GetReturnTypeOfSignature(signatures[0])) {
		return false
	}
	registryType := typeChecker.GetTypeAtLocation(registry)
	if len(path.Elements()) < 2 || factory.Alias() == nil || factory.Alias().Symbol() == nil {
		return false
	}
	prefix, segments := tsx.Unreparse(path.Elements()[0]), path.Elements()[1:]
	group := registryGroup(registryType, prefix, segments, typeChecker)
	if group == nil {
		return false
	}
	for _, segment := range segments {
		segment = tsx.Unreparse(segment)
		if !ast.IsStringLiteral(segment) {
			return false
		}
		property := metadataDeclaration(typeChecker.GetPropertyOfType(group, segment.Text()))
		if property == nil {
			return false
		}
		group = typeChecker.GetTypeAtLocation(property)
	}
	element := arrayElement(group, typeChecker)
	return element != nil && element.Alias() != nil && element.Alias().Symbol() == factory.Alias().Symbol()
}

func dictionaryReason(original *ast.Node, typeChecker *checker.Checker) string {
	input := sharedmisc.SingleUseConstValue(original, typeChecker, nil)
	if input == nil {
		input = original
	}
	if !ast.IsCallExpression(input) {
		return ""
	}
	if extensionFactories(input, original, typeChecker) {
		return "Combines sections supplied by registered extensions. Review the copy cost if extensions produce many sections."
	}
	source := input
	method := metadataExpression(input)
	if ast.IsPropertyAccessExpression(method) && (method.Name().Text() == "filter" || method.Name().Text() == "sort") &&
		collections.IsStandardArrayCall(input, typeChecker) {
		source = metadataExpression(method)
	}
	argument := collections.EnumeratedArgument(source, typeChecker)
	if argument == nil {
		return ""
	}
	if typeLiteralMembers(original, typeChecker) {
		return schemaReason
	}
	value := ast.SkipOuterExpressions(argument, ast.OEKAll)
	fields := value
	if ast.IsBinaryExpression(value) {
		binary := value.AsBinaryExpression()
		right := tsx.Unreparse(binary.Right)
		if collections.FallbackOperators.Has(binary.OperatorToken.Kind) && ast.IsObjectLiteralExpression(right) && len(right.Properties()) == 0 {
			fields = ast.SkipOuterExpressions(tsx.Unreparse(binary.Left), ast.OEKAll)
		}
	}
	indexes := typeChecker.GetIndexInfosOfType(typeChecker.GetTypeAtLocation(fields))
	if len(indexes) != 0 && allLocalInputs(fields, typeChecker, func(argument *ast.Node) bool {
		return ast.IsPropertyAccessExpression(argument) && argument.Name().Text() == "attributes" &&
			hasFields(typeChecker.GetTypeAtLocation(metadataExpression(argument)), typeChecker, "uid", "tableName", "indexes", "foreignKeys")
	}) {
		return "Local callers pass model attribute declarations. Review the copy cost if other callers supply runtime dictionaries."
	}
	for _, index := range indexes {
		if !coresyntaxast.HasBitFlag(index.KeyType().Flags(), checker.TypeFlagsString) {
			continue
		}
		typ := index.ValueType()
		if attributeDefinition(typ, typeChecker) || layoutDictionary(fields, typ, typeChecker) {
			return schemaReason
		}
		if routerRegistry(typ, typeChecker) || pluginOptions(original, fields, typ, typeChecker) {
			return configurationReason
		}
	}
	return ""
}

// A paginated action supplies one page to an option-state reducer. A batch of
// documents passed directly by a caller can instead contain every selected row.
func paginatedOptions(input *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(input) {
		return false
	}
	name := input.Name().Text()
	if (name != "docs" && name != "items" && name != "results") || !sharedmisc.HasUseClientDirective(ast.GetSourceFileOfNode(input)) {
		return false
	}
	page := metadataExpression(input)
	if !ast.IsIdentifier(page) || !hasFields(typeChecker.GetTypeAtLocation(page), typeChecker, "limit", "totalPages", "hasNextPage") {
		return false
	}
	field := astkit.ValueDeclaration(page, typeChecker)
	if field == nil || !ast.IsBindingElement(field) || !ast.IsObjectBindingPattern(tsx.Parent(field)) {
		return false
	}
	declaration := tsx.Parent(tsx.Parent(field))
	if !ast.IsVariableDeclaration(declaration) {
		return false
	}
	initial := tsx.Unreparse(declaration.Initializer())
	if initial == nil || !ast.IsIdentifier(initial) {
		return false
	}
	if !ast.IsVariableDeclarationList(tsx.Parent(declaration)) || tsx.Parent(declaration).Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	reducer := tsx.FindAncestor(input, ast.IsFunctionLike)
	if reducer == nil || !ast.IsArrowFunction(reducer) || tsx.DeclaredType(reducer) == nil || len(tsx.Parameters(reducer)) != 2 {
		return false
	}
	parameters := tsx.Parameters(reducer)
	state, action := parameters[0], parameters[1]
	if !typeChecker.GetTypeAtLocation(action).IsUnion() || astkit.ValueDeclaration(initial, typeChecker) != action {
		return false
	}
	option := arrayElement(typeChecker.GetTypeAtLocation(state), typeChecker)
	output := arrayElement(typeChecker.GetTypeAtLocation(tsx.DeclaredType(reducer)), typeChecker)
	return option != nil && option.Symbol() != nil && output != nil && option.Symbol() == output.Symbol() &&
		hasFields(option, typeChecker, "label", "value", "options")
}

// A numeric path segment is displayed as a one-based index on the preceding
// label. A separator or an unrelated localization import is insufficient.
func formatsPathIndex(reduce *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(reduce) {
		return false
	}
	callback := collections.SyncCallback(metadataFirstArgument(reduce))
	if callback == nil || !ast.IsBlock(tsx.Unreparse(callback.Body())) || len(tsx.Parameters(callback)) < 2 {
		return false
	}
	segment := tsx.Parameters(callback)[1].Name()
	if segment == nil || !ast.IsIdentifier(segment) {
		return false
	}
	body := tsx.Unreparse(callback.Body())
	branch := core.FirstOrNil(tsx.Statements(body))
	if branch == nil || !ast.IsIfStatement(branch) || !ast.IsCallExpression(metadataExpression(branch)) {
		return false
	}
	test := metadataExpression(metadataExpression(branch))
	if !ast.IsPropertyAccessExpression(test) || test.Name().Text() != "test" ||
		!ast.IsRegularExpressionLiteral(metadataExpression(test)) || metadataExpression(test).Text() != `/^\d+$/` {
		return false
	}
	uses := coresyntaxast.ReferencesOf(segment, body, typeChecker)
	if core.FirstOrNil(uses) != metadataFirstArgument(metadataExpression(branch)) {
		return false
	}
	return core.Some(uses, func(use *ast.Node) bool {
		call := tsx.Parent(use)
		thenStatement := branch.AsIfStatement().ThenStatement
		if !ast.IsCallExpression(call) || !ast.IsIdentifier(metadataExpression(call)) || metadataExpression(call).Text() != "Number" ||
			metadataFirstArgument(call) != use || use.Pos() < thenStatement.Pos() || use.End() > thenStatement.End() {
			return false
		}
		sum := tsx.Parent(call)
		if !ast.IsBinaryExpression(sum) {
			return false
		}
		binary := sum.AsBinaryExpression()
		right := tsx.Unreparse(binary.Right)
		return tsx.Unreparse(binary.Left) == call && binary.OperatorToken.Kind == ast.KindPlusToken &&
			ast.IsNumericLiteral(right) && right.Text() == "1" && ast.IsTemplateSpan(tsx.Parent(sum)) &&
			ast.IsArrayLiteralExpression(tsx.Parent(tsx.Parent(tsx.Parent(sum))))
	})
}

var breadcrumbSeparator = jsre.MustCompile(`^\s+[›»>]\s+$`, "")

func breadcrumbLabel(input *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(input) {
		return false
	}
	join := tsx.Parent(tsx.Parent(tsx.Parent(input)))
	if !ast.IsPropertyAccessExpression(join) || join.Name().Text() != "join" || !ast.IsCallExpression(tsx.Parent(join)) {
		return false
	}
	separator := metadataFirstArgument(tsx.Parent(join))
	if separator == nil || !ast.IsStringLiteralLike(separator) || !breadcrumbSeparator.Test(separator.Text()) {
		return false
	}
	formatter := tsx.Parent(tsx.Parent(join))
	if !ast.IsArrowFunction(formatter) || len(tsx.Parameters(formatter)) != 1 || astkit.ValueDeclaration(input, typeChecker) != tsx.Parameters(formatter)[0] {
		return false
	}
	element := arrayElement(typeChecker.GetTypeAtLocation(input), typeChecker)
	if element == nil || element.Flags() != checker.TypeFlagsString {
		return false
	}
	return formatsPathIndex(metadataExpression(join), typeChecker)
}

func metadataReduceReason(input *ast.Node, typeChecker *checker.Checker) string {
	if paginatedOptions(input, typeChecker) {
		return "Builds UI options from a paginated action. Check page sizes and whether the API can return all options at once."
	}
	if breadcrumbLabel(input, typeChecker) {
		return "Formats a breadcrumb for display. Review the copy cost for deep paths or formatting repeated across many entries."
	}
	if nestedFields(input, typeChecker) || constraintColumns(input, typeChecker) || layoutFields(input, typeChecker) || relationTargets(input, typeChecker) {
		return schemaReason
	}
	if configuredNames(input, typeChecker) {
		return configurationReason
	}
	if ast.IsIdentifier(input) && modelNameGroups(input, typeChecker) {
		return "Local calls enumerate model identifiers and fixed names. Review copy costs for large or generated schemas."
	}
	return dictionaryReason(input, typeChecker)
}
