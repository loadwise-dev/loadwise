// Port of lib/performance/collections/metadata-projection.ts.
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

func projectsName(result, field *ast.Node) bool {
	if !ast.IsObjectLiteralExpression(result) {
		return false
	}
	return core.Some(result.Properties(), func(property *ast.Node) bool {
		if !ast.IsPropertyAssignment(property) || !ast.IsComputedPropertyName(property.Name()) {
			return false
		}
		key := metadataExpression(property.Name())
		return ast.IsPropertyAccessExpression(key) && ast.IsIdentifier(metadataExpression(key)) &&
			metadataExpression(key).Text() == field.Text() && key.Name().Text() == "name"
	})
}

// A mutable tuple is evidence about the expected record shape, not a runtime limit.
func tupleFields(call, input *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(input) || !ast.IsIdentifier(metadataExpression(input)) {
		return false
	}
	declaration := astkit.ValueDeclaration(input.Name(), typeChecker)
	if declaration == nil || !ast.IsPropertySignatureDeclaration(declaration) || tsx.DeclaredType(declaration) == nil ||
		!ast.IsTupleTypeNode(tsx.DeclaredType(declaration)) {
		return false
	}
	fields := tsx.DeclaredType(declaration).Elements()
	if len(fields) > collections.SmallLiteralLimit || core.Some(fields, func(field *ast.Node) bool {
		return ast.IsRestTypeNode(field) || (ast.IsNamedTupleMember(field) && field.AsNamedTupleMember().DotDotDotToken != nil)
	}) {
		return false
	}
	callback := collections.SyncCallback(metadataFirstArgument(call))
	if callback == nil || len(tsx.Parameters(callback)) < 2 {
		return false
	}
	item := tsx.Parameters(callback)[1].Name()
	body := tsx.Unreparse(callback.Body())
	if item == nil || !ast.IsIdentifier(item) || ast.IsBlock(body) || !projectsName(ast.SkipOuterExpressions(body, ast.OEKAll), item) {
		return false
	}
	if !hasFields(typeChecker.GetTypeAtLocation(item), typeChecker, "name", "values") {
		return false
	}
	owner := astkit.ValueDeclaration(metadataExpression(input), typeChecker)
	return core.Every(coresyntaxast.ReferencesOf(metadataExpression(input), ast.GetSourceFileOfNode(input).AsNode(), typeChecker), func(use *ast.Node) bool {
		if tsx.Parent(use) == owner || use.Pos() >= input.Pos() {
			return true
		}
		return ast.IsPropertyAccessExpression(tsx.Parent(use)) && tsx.Parent(use).Name().Text() != input.Name().Text()
	})
}

var sourceExtension = jsre.MustCompile(`^\.[cm]?[jt]sx?$`, "")

func filtersSourceFiles(call, parameter *ast.Node, typeChecker *checker.Checker) bool {
	name, initializer := parameter.Name(), tsx.Unreparse(parameter.Initializer())
	if !ast.IsIdentifier(name) || initializer == nil || !ast.IsArrayLiteralExpression(initializer) || len(initializer.Elements()) == 0 ||
		!core.Every(initializer.Elements(), func(entry *ast.Node) bool {
			entry = tsx.Unreparse(entry)
			return ast.IsStringLiteral(entry) && sourceExtension.Test(entry.Text())
		}) {
		return false
	}
	files := tsx.Parent(call)
	if !ast.IsVariableDeclaration(files) || !ast.IsIdentifier(files.Name()) {
		return false
	}
	return core.Some(coresyntaxast.ReferencesOf(files.Name(), tsx.Parent(parameter), typeChecker), func(use *ast.Node) bool {
		filter := tsx.Parent(tsx.Parent(use))
		return coresyntaxast.IsMemberCall(filter) && metadataExpression(metadataExpression(filter)) == use &&
			metadataExpression(filter).Name().Text() == "filter" && len(coresyntaxast.ReferencesOf(name, filter, typeChecker)) != 0
	})
}

func moduleGlobs(call, input *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(input) {
		return false
	}
	parameter := astkit.ValueDeclaration(input, typeChecker)
	if parameter == nil || !ast.IsParameterDeclaration(parameter) || !ast.IsFunctionLike(tsx.Parent(parameter)) {
		return false
	}
	callback := collections.SyncCallback(metadataFirstArgument(call))
	if callback == nil || len(tsx.Parameters(callback)) < 2 {
		return false
	}
	pattern := tsx.Parameters(callback)[1].Name()
	body := tsx.Unreparse(callback.Body())
	if pattern == nil || !ast.IsIdentifier(pattern) || !ast.IsBlock(body) {
		return false
	}
	statement := core.FirstOrNil(tsx.Statements(body))
	if statement == nil || !ast.IsReturnStatement(statement) {
		return false
	}
	returned := metadataExpression(statement)
	if returned == nil || !coresyntaxast.IsMemberCall(returned) || metadataExpression(returned).Name().Text() != "concat" {
		return false
	}
	glob := metadataFirstArgument(returned)
	if glob == nil || !ast.IsCallExpression(glob) || len(coresyntaxast.ReferencesOf(pattern, glob, typeChecker)) == 0 {
		return false
	}
	binding := coresyntaxast.ImportedMember(metadataExpression(glob), typeChecker)
	if binding == nil || binding.Module != "glob" || binding.Exported == nil || (*binding.Exported != "globSync" && *binding.Exported != "sync") {
		return false
	}
	return core.Some(tsx.Parameters(tsx.Parent(parameter)), func(option *ast.Node) bool { return filtersSourceFiles(call, option, typeChecker) })
}

func methodDocs(call, input *ast.Node, typeChecker *checker.Checker) bool {
	if !coresyntaxast.IsMemberCall(input) || metadataExpression(input).Name().Text() != "entries" {
		return false
	}
	dictionary := collections.EnumeratedArgument(input, typeChecker)
	if dictionary == nil || !ast.IsPropertyAccessExpression(dictionary) || !ast.IsIdentifier(metadataExpression(dictionary)) ||
		(dictionary.Name().Text() != "methods" && dictionary.Name().Text() != "functions") {
		return false
	}
	lookup := sharedmisc.ConstInitializer(metadataExpression(dictionary), typeChecker)
	if lookup == nil || !coresyntaxast.IsMemberCall(lookup) || metadataExpression(lookup).Name().Text() != "find" ||
		coresyntaxast.ResolveImportedBinding(metadataExpression(metadataExpression(lookup)), typeChecker, nil) == nil {
		return false
	}
	callback := collections.SyncCallback(metadataFirstArgument(call))
	if callback == nil || len(tsx.Parameters(callback)) < 2 {
		return false
	}
	pair := tsx.Parameters(callback)[1].Name()
	body := tsx.Unreparse(callback.Body())
	if pair == nil || !ast.IsArrayBindingPattern(pair) || !ast.IsBlock(body) || len(pair.Elements()) < 2 {
		return false
	}
	value := pair.Elements()[1]
	statements := tsx.Statements(body)
	if !ast.IsBindingElement(value) || value.Name() == nil || !ast.IsIdentifier(value.Name()) || len(statements) == 0 {
		return false
	}
	result := statements[len(statements)-1]
	if !ast.IsReturnStatement(result) || metadataExpression(result) == nil {
		return false
	}
	return core.Some(coresyntaxast.ReferencesOf(value.Name(), metadataExpression(result), typeChecker), func(reference *ast.Node) bool {
		parent := tsx.Parent(reference)
		return ast.IsPropertyAccessExpression(parent) && (parent.Name().Text() == "doc" || parent.Name().Text() == "documentation")
	})
}

var schemaMetadata = jsre.MustCompile(`(?:Field|Column)Metadata$`, "")

func schemaParameter(input *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsIdentifier(input) {
		return nil
	}
	parameter := astkit.ValueDeclaration(input, typeChecker)
	if parameter == nil || !ast.IsParameterDeclaration(parameter) || tsx.DeclaredType(parameter) == nil || !ast.IsArrayTypeNode(tsx.DeclaredType(parameter)) {
		return nil
	}
	item := tsx.DeclaredType(parameter).AsArrayTypeNode().ElementType
	if !ast.IsTypeReferenceNode(item) || !ast.IsIdentifier(item.AsTypeReferenceNode().TypeName) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(item.AsTypeReferenceNode().TypeName)
	if symbol == nil {
		return nil
	}
	specifier := core.Find(symbol.Declarations, ast.IsImportSpecifier)
	if specifier == nil {
		return nil
	}
	name := specifier.AsImportSpecifier().PropertyName
	if name == nil {
		name = specifier.Name()
	}
	if schemaMetadata.Test(name.Text()) {
		return parameter
	}
	return nil
}

func fieldProperty(expression, item *ast.Node, name string) bool {
	return ast.IsPropertyAccessExpression(expression) && expression.Name().Text() == name &&
		ast.IsIdentifier(metadataExpression(expression)) && metadataExpression(expression).Text() == item.Text()
}

func appendedValue(statement *ast.Node) *ast.Node {
	if !ast.IsReturnStatement(statement) {
		return nil
	}
	list := metadataExpression(statement)
	if list == nil || !ast.IsArrayLiteralExpression(list) || len(list.Elements()) != 2 {
		return nil
	}
	if ast.IsSpreadElement(tsx.Unreparse(list.Elements()[0])) {
		return tsx.Unreparse(list.Elements()[1])
	}
	return nil
}

func compositeCondition(guard, item *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIfStatement(guard) || guard.AsIfStatement().ElseStatement != nil {
		return false
	}
	predicate := metadataExpression(guard)
	if !ast.IsCallExpression(predicate) || !ast.IsIdentifier(metadataExpression(predicate)) ||
		!core.Some(tsx.Arguments(predicate), func(argument *ast.Node) bool {
			return fieldProperty(tsx.Unreparse(argument), item, "type")
		}) {
		return false
	}
	branch := guard.AsIfStatement().ThenStatement
	if !ast.IsBlock(branch) || len(tsx.Statements(branch)) != 1 {
		return false
	}
	output := appendedValue(tsx.Statements(branch)[0])
	if output == nil || !ast.IsSpreadElement(output) || !coresyntaxast.IsMemberCall(metadataExpression(output)) ||
		metadataExpression(metadataExpression(output)).Name().Text() != "entries" {
		return false
	}
	formatted := collections.EnumeratedArgument(metadataExpression(output), typeChecker)
	return formatted != nil && ast.IsCallExpression(formatted) && ast.IsIdentifier(metadataExpression(formatted))
}

// The field selects a condition from a separate input. Iterating query results
// or constructing one operation per record is a different cost profile.
func schemaConditions(call, input *ast.Node, typeChecker *checker.Checker) bool {
	parameter := schemaParameter(input, typeChecker)
	if parameter == nil {
		return false
	}
	callback := collections.SyncCallback(metadataFirstArgument(call))
	if callback == nil || len(tsx.Parameters(callback)) < 2 {
		return false
	}
	item := tsx.Parameters(callback)[1].Name()
	body := tsx.Unreparse(callback.Body())
	if item == nil || !ast.IsIdentifier(item) || !ast.IsBlock(body) {
		return false
	}
	statements := tsx.Statements(body)
	if len(statements) != 2 || !compositeCondition(statements[0], item, typeChecker) {
		return false
	}
	pair := appendedValue(statements[1])
	if pair == nil || !ast.IsArrayLiteralExpression(pair) || len(pair.Elements()) != 2 {
		return false
	}
	name, value := tsx.Unreparse(pair.Elements()[0]), tsx.Unreparse(pair.Elements()[1])
	if !fieldProperty(name, item, "name") || !ast.IsElementAccessExpression(value) ||
		!fieldProperty(tsx.Unreparse(value.AsElementAccessExpression().ArgumentExpression), item, "name") {
		return false
	}
	condition := metadataExpression(value)
	if !ast.IsPropertyAccessExpression(condition) || condition.Name().Text() != "where" {
		return false
	}
	root := metadataExpression(condition)
	for ast.IsPropertyAccessExpression(root) {
		root = metadataExpression(root)
	}
	if !ast.IsIdentifier(root) {
		return false
	}
	source := astkit.ValueDeclaration(root, typeChecker)
	return source != nil && source != parameter && ast.IsParameterDeclaration(source) && tsx.Parent(source) == tsx.Parent(parameter)
}

func keepsEntries(call *ast.Node) bool {
	callback := collections.SyncCallback(metadataFirstArgument(call))
	if callback == nil || len(tsx.Parameters(callback)) < 2 {
		return false
	}
	pair := tsx.Parameters(callback)[1].Name()
	result := tsx.Unreparse(callback.Body())
	if pair == nil || !ast.IsArrayBindingPattern(pair) || ast.IsBlock(result) || len(pair.Elements()) < 2 {
		return false
	}
	name, value := pair.Elements()[0], pair.Elements()[1]
	if !ast.IsBindingElement(name) || !ast.IsBindingElement(value) || name.Name() == nil || value.Name() == nil ||
		!ast.IsIdentifier(name.Name()) || !ast.IsIdentifier(value.Name()) {
		return false
	}
	body := ast.SkipOuterExpressions(result, ast.OEKAll)
	if !ast.IsObjectLiteralExpression(body) || len(body.Properties()) != 2 {
		return false
	}
	field := body.Properties()[1]
	if !ast.IsPropertyAssignment(field) || !ast.IsComputedPropertyName(field.Name()) {
		return false
	}
	key := metadataExpression(field.Name())
	initial := tsx.Unreparse(field.Initializer())
	return ast.IsIdentifier(key) && key.Text() == name.Name().Text() && ast.IsIdentifier(initial) && initial.Text() == value.Name().Text()
}

func relationFields(input *ast.Node, typeChecker *checker.Checker) bool {
	if !coresyntaxast.IsMemberCall(input) || metadataExpression(input).Name().Text() != "filter" {
		return false
	}
	entries := metadataExpression(metadataExpression(input))
	if !coresyntaxast.IsMemberCall(entries) || metadataExpression(entries).Name().Text() != "entries" {
		return false
	}
	fields := collections.EnumeratedArgument(entries, typeChecker)
	if fields == nil || !ast.IsIdentifier(fields) || fields.Text() != "attributes" {
		return false
	}
	callback := collections.SyncCallback(metadataFirstArgument(input))
	if callback == nil || len(tsx.Parameters(callback)) == 0 {
		return false
	}
	pair := tsx.Parameters(callback)[0].Name()
	if pair == nil || !ast.IsArrayBindingPattern(pair) || len(pair.Elements()) < 2 {
		return false
	}
	value := pair.Elements()[1]
	if !ast.IsBindingElement(value) || value.Name() == nil || !ast.IsIdentifier(value.Name()) {
		return false
	}
	result := tsx.Unreparse(callback.Body())
	if ast.IsBlock(result) {
		result = core.FirstOrNil(tsx.Statements(result))
	}
	if result == nil {
		return false
	}
	condition := result
	if ast.IsReturnStatement(result) {
		condition = metadataExpression(result)
	}
	for condition != nil && ast.IsBinaryExpression(condition) && condition.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
		condition = tsx.Unreparse(condition.AsBinaryExpression().Left)
	}
	if condition == nil || !ast.IsBinaryExpression(condition) {
		return false
	}
	binary := condition.AsBinaryExpression()
	right := tsx.Unreparse(binary.Right)
	return binary.OperatorToken.Kind == ast.KindEqualsEqualsEqualsToken && fieldProperty(tsx.Unreparse(binary.Left), value.Name(), "type") &&
		ast.IsStringLiteral(right) && right.Text() == "relation"
}

func metadataProjectionReason(call, input *ast.Node, typeChecker *checker.Checker) string {
	if relationFields(input, typeChecker) && keepsEntries(call) {
		return "Selects relation attributes from a model definition. Review generated models with many relations."
	}
	if tupleFields(call, input, typeChecker) {
		return "Projects named fields declared as a short tuple on one record. Review if the actual field list can grow."
	}
	if moduleGlobs(call, input, typeChecker) {
		return "Merges batches of source files found per glob pattern. Review many patterns or large overlapping result sets."
	}
	if methodDocs(call, input, typeChecker) {
		return "Indexes method documentation for one entry in an imported registry. Review generated registries with many methods."
	}
	if schemaConditions(call, input, typeChecker) {
		return "Projects schema fields into conditions for one where clause. Review wide schemas and frequently repeated projections."
	}
	return ""
}
