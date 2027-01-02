package orminstance

// mongoose-aggregate-uncast-id: Mongoose does not auto-cast strings to ObjectId inside aggregate()
// $match stages. mongoose-hydrate-for-to-object: Hydrating a Mongoose Document only to immediately
// convert it via .toObject()/.toJSON().
import (
	"encoding/json"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode2"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	uncastIDRule = "mongoose-aggregate-uncast-id"
	hydrateRule  = "mongoose-hydrate-for-to-object"
)

func isNullComparisonOperator(kind ast.Kind) bool {
	return kind == ast.KindEqualsEqualsToken || kind == ast.KindEqualsEqualsEqualsToken ||
		kind == ast.KindExclamationEqualsToken || kind == ast.KindExclamationEqualsEqualsToken
}

// A schema with a String `_id` (UUID keys) stores strings, so matching `_id` against a string is
// correct there.
var stringIDType = jsre.MustCompile(`^(?:mongoose\.)?(?:Schema\.Types\.)?String$`, "")

// Schema-level toObject/toJSON options or overrides (transforms that strip secrets, virtuals) run
// only on hydrated documents, so `.lean()` would change the output.
var plainOutputCustomization = jsre.MustCompile(`\b(?:toJSON|toObject)\s*:|\.set\(\s*['"](?:toJSON|toObject)['"]|\bmethods\.(?:toJSON|toObject)\b`, "")

var programScans = rule.NewKey[map[*jsre.Regexp]bool]("R-perf-orm-instance.programScans")
var nodeModulesPath = jsre.MustCompile(`[\\/]node_modules[\\/]`, "")

func programSourceMatches(program *rule.Program, pattern *jsre.Regexp) bool {
	if program == nil || program.TS == nil {
		return false
	}
	files := program.TS.SourceFiles()
	if files == nil {
		return false
	}
	scans := programScans.InProgram(program, func() map[*jsre.Regexp]bool { return make(map[*jsre.Regexp]bool) })
	if known, ok := scans[pattern]; ok {
		return known
	}
	matches := slices.ContainsFunc(files, func(file *ast.SourceFile) bool {
		return !file.IsDeclarationFile && !nodeModulesPath.Test(file.FileName()) && pattern.Test(file.Text())
	})
	scans[pattern] = matches
	return matches
}

func sourceValue(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := sharedmisc.UnwrapExpression(node)
	if !ast.IsIdentifier(value) && !ast.IsPropertyAccessExpression(value) {
		return value
	}
	if initializer := perfanalysis.InitializerOf(value, typeChecker); initializer != nil {
		return initializer
	}
	symbol := perfanalysis.ResolvedSymbol(value, typeChecker)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsExportAssignment(symbol.ValueDeclaration) {
		return value
	}
	exported := sharedmisc.UnwrapExpression(symbol.ValueDeclaration.Expression())
	if initializer := perfanalysis.InitializerOf(exported, typeChecker); initializer != nil {
		return initializer
	}
	return exported
}

func overrideReceiver(expression *ast.Node) *ast.Node {
	if ast.IsCallExpression(expression) && ast.IsPropertyAccessExpression(tsx.Unreparse(expression.Expression())) {
		access := tsx.Unreparse(expression.Expression())
		arguments := tsx.Arguments(expression)
		if access.Name().Text() == "set" && len(arguments) > 0 {
			option := tsx.Unreparse(arguments[0])
			if ast.IsStringLiteralLike(option) && (option.Text() == "toObject" || option.Text() == "toJSON") {
				return tsx.Unreparse(access.Expression())
			}
		}
	}
	if !ast.IsBinaryExpression(expression) || expression.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return nil
	}
	target := tsx.Unreparse(expression.AsBinaryExpression().Left)
	if !ast.IsPropertyAccessExpression(target) || (target.Name().Text() != "toObject" && target.Name().Text() != "toJSON") {
		return nil
	}
	methods := tsx.Unreparse(target.Expression())
	if ast.IsPropertyAccessExpression(methods) && methods.Name().Text() == "methods" {
		return tsx.Unreparse(methods.Expression())
	}
	return nil
}

// Overrides can be registered after construction, alongside entirely unrelated schemas.
func hasConversionOverride(schema *ast.Node, typeChecker *checker.Checker) bool {
	source := ast.GetSourceFileOfNode(schema)
	if !plainOutputCustomization.Test(source.Text()) {
		return false
	}
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsExpressionStatement(statement) {
			continue
		}
		receiver := overrideReceiver(tsx.Unreparse(statement.Expression()))
		if receiver != nil && sourceValue(receiver, typeChecker) == schema {
			return true
		}
	}
	return false
}

func modelSchema(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	method := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(method) {
		return nil
	}
	model := sourceValue(method.Expression(), typeChecker)
	if !ast.IsCallExpression(model) || len(tsx.Arguments(model)) < 2 {
		return nil
	}
	return sourceValue(tsx.Arguments(model)[1], typeChecker)
}

// A nested document's _id does not change the collection's own key.
func hasStringID(schema *ast.Node, typeChecker *checker.Checker) bool {
	if schema == nil {
		return false
	}
	if ast.IsNewExpression(schema) || ast.IsCallExpression(schema) {
		arguments := tsx.Arguments(schema)
		if len(arguments) == 0 {
			return false
		}
		schema = sourceValue(arguments[0], typeChecker)
	}
	if !ast.IsObjectLiteralExpression(schema) {
		return false
	}
	value := idValue(schema)
	if value == nil {
		return false
	}
	value = sharedmisc.UnwrapExpression(value)
	if ast.IsObjectLiteralExpression(value) {
		property, unknown := coresyntaxast.EffectiveProperty(value, "type", nil, 0)
		if unknown || property == nil || !ast.IsPropertyAssignment(property) {
			return false
		}
		value = sharedmisc.UnwrapExpression(property.Initializer())
	}
	if ast.IsStringLiteralLike(value) {
		return value.Text() == "String"
	}
	return stringIDType.Test(tsx.Text(ast.GetSourceFileOfNode(value), value))
}

func hasPlainOutputCustomization(call *ast.Node, typeChecker *checker.Checker) bool {
	schema := modelSchema(call, typeChecker)
	if schema == nil {
		return false
	}
	pattern := plainOutputCustomization
	if pattern.Test(tsx.Text(ast.GetSourceFileOfNode(schema), schema)) {
		return true
	}
	if ast.IsNewExpression(schema) || ast.IsCallExpression(schema) {
		for _, argument := range tsx.Arguments(schema) {
			value := sourceValue(argument, typeChecker)
			if pattern.Test(tsx.Text(ast.GetSourceFileOfNode(value), value)) {
				return true
			}
		}
	}
	return hasConversionOverride(schema, typeChecker)
}

// Mongoose only: Sequelize and other ORMs also name their base class `Model` and offer
// findOne/toJSON. Without mongoose types, declaredInPackage still accepts a receiver initialized
// from `mongoose.model(...)` / `model(...)`.
func isMongooseCall(call *ast.Node, context *rule.Context) bool {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	return ast.IsPropertyAccessExpression(callee) && perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, []string{"mongoose"})
}

func calledName(call *ast.Node) string {
	target := sharedmisc.UnwrapExpression(call.Expression())
	if ast.IsIdentifier(target) {
		return target.Text()
	}
	if ast.IsPropertyAccessExpression(target) {
		return target.Name().Text()
	}
	return ""
}

func isObjectIdExpression(node *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(node)
	if !ast.IsNewExpression(value) && !ast.IsCallExpression(value) {
		return false
	}
	return slices.Contains([]string{"ObjectId", "createFromHexString", "createFromTime"}, calledName(value))
}

// Only a plain string type: a union such as `string | ObjectId` may already hold an ObjectId.
func isStringTypedOrLiteral(node *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(node)
	if ast.IsStringLiteralLike(value) || ast.IsTemplateExpression(value) {
		return true
	}
	typ := typeChecker.GetTypeAtLocation(value)
	return typ != nil && typ.Flags()&(checker.TypeFlagsString|checker.TypeFlagsStringLiteral) != 0
}

func matchFilter(element *ast.Node) *ast.Node {
	stage := sharedmisc.UnwrapExpression(element)
	if !ast.IsObjectLiteralExpression(stage) {
		return nil
	}
	property, unknown := coresyntaxast.EffectiveProperty(stage, "$match", nil, 0)
	if unknown || property == nil || !ast.IsPropertyAssignment(property) {
		return nil
	}
	filter := sharedmisc.UnwrapExpression(property.Initializer())
	if ast.IsObjectLiteralExpression(filter) {
		return filter
	}
	return nil
}

func idValue(filter *ast.Node) *ast.Node {
	property, unknown := coresyntaxast.EffectiveProperty(filter, "_id", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if unknown || property == nil {
		return nil
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name()
	}
	if ast.IsPropertyAssignment(property) {
		return tsx.Unreparse(property.Initializer())
	}
	return nil
}

func isUncastStringId(value *ast.Node, typeChecker *checker.Checker) bool {
	if isObjectIdExpression(value) || ast.IsObjectLiteralExpression(sharedmisc.UnwrapExpression(value)) {
		return false
	}
	return isStringTypedOrLiteral(value, typeChecker)
}

func changesId(element *ast.Node) bool {
	stage := sharedmisc.UnwrapExpression(element)
	if !ast.IsObjectLiteralExpression(stage) {
		return true
	}
	replacesDocumentID := []string{"$group", "$bucket", "$bucketAuto", "$replaceRoot", "$replaceWith", "$count", "$facet", "$sortByCount"}
	return slices.ContainsFunc(stage.Properties(), func(property *ast.Node) bool {
		name, _ := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if name == "" || slices.Contains(replacesDocumentID, name) {
			return true
		}
		if !slices.Contains([]string{"$project", "$set", "$addFields"}, name) || !ast.IsPropertyAssignment(property) {
			return false
		}
		projection := sharedmisc.UnwrapExpression(property.Initializer())
		if !ast.IsObjectLiteralExpression(projection) {
			return true
		}
		return slices.ContainsFunc(projection.Properties(), func(field *ast.Node) bool {
			if fieldName, known := coresyntaxast.StaticPropertyName(field.Name(), nil); fieldName != "_id" {
				return !known
			}
			if name != "$project" || !ast.IsPropertyAssignment(field) {
				return true
			}
			value := sharedmisc.UnwrapExpression(field.Initializer())
			return value.Kind != ast.KindTrueKeyword && !(ast.IsNumericLiteral(value) && value.Text() == "1")
		})
	})
}

func checkAggregateUncastId(call *ast.Node, context *rule.Context) {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return
	}
	pipeline := sharedmisc.UnwrapExpression(arguments[0])
	if !ast.IsArrayLiteralExpression(pipeline) || hasStringID(modelSchema(call, context.Checker), context.Checker) {
		return
	}
	for _, element := range pipeline.Elements() {
		if changesId(element) {
			break
		}
		filter := matchFilter(element)
		if filter == nil {
			continue
		}
		if value := idValue(filter); value != nil && isUncastStringId(value, context.Checker) {
			context.Report(value, uncastIDRule,
				"Mongoose does not auto-cast strings to ObjectId inside `aggregate()` `$match` stages, so matching `_id` against a plain string silently returns no documents. Wrap the value in `new Types.ObjectId(id)`.", "", nil)
		}
	}
}

// `value.toObject()` / `value?.toJSON()` with no options: options such as `{ virtuals: true }` need
// a Document.
func isPlainConversion(value *ast.Node) bool {
	access := tsx.Parent(value)
	if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != value {
		return false
	}
	if access.Name().Text() != "toObject" && access.Name().Text() != "toJSON" {
		return false
	}
	call := tsx.Parent(access)
	return ast.IsCallExpression(call) && tsx.Unreparse(call.Expression()) == access && len(tsx.Arguments(call)) == 0
}

// `docs.map((doc) => doc.toObject())`
func isMappedToPlain(value *ast.Node) bool {
	access := tsx.Parent(value)
	if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != value || access.Name().Text() != "map" {
		return false
	}
	call := tsx.Parent(access)
	if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != access || len(tsx.Arguments(call)) != 1 {
		return false
	}
	callback := sharedmisc.UnwrapExpression(tsx.Arguments(call)[0])
	if !ast.IsArrowFunction(callback) || len(tsx.Parameters(callback)) != 1 || ast.IsBlock(callback.Body()) {
		return false
	}
	parameter := tsx.Parameters(callback)[0].Name()
	body := sharedmisc.UnwrapExpression(callback.Body())
	if !ast.IsCallExpression(body) || !ast.IsPropertyAccessExpression(tsx.Unreparse(body.Expression())) {
		return false
	}
	receiver := tsx.Unreparse(tsx.Unreparse(body.Expression()).Expression())
	return ast.IsIdentifier(parameter) && ast.IsIdentifier(receiver) && receiver.Text() == parameter.Text() && isPlainConversion(receiver)
}

func convertsToPlain(value *ast.Node) bool {
	return isPlainConversion(value) || isMappedToPlain(value)
}

func isNullLiteral(node *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(node)
	return value.Kind == ast.KindNullKeyword || (ast.IsIdentifier(value) && value.Text() == "undefined")
}

// `if (!doc)`, `doc ? ... : ...`, `doc === null`: a not-found check, which a lean result supports
// the same way.
func isPresenceCheck(reference *ast.Node) bool {
	parent := tsx.Parent(reference)
	if ast.IsPrefixUnaryExpression(parent) {
		return parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
	}
	if ast.IsIfStatement(parent) {
		return tsx.Unreparse(parent.Expression()) == reference
	}
	if ast.IsConditionalExpression(parent) {
		return tsx.Unreparse(parent.AsConditionalExpression().Condition) == reference
	}
	if ast.IsBinaryExpression(parent) && isNullComparisonOperator(parent.AsBinaryExpression().OperatorToken.Kind) {
		comparison := parent.AsBinaryExpression()
		if tsx.Unreparse(comparison.Left) == reference {
			return isNullLiteral(comparison.Right)
		}
		return isNullLiteral(comparison.Left)
	}
	return false
}

type resultReferences func(identifier, scope *ast.Node) []*ast.Node

func resultReferencesOf(typeChecker *checker.Checker) resultReferences {
	return func(identifier, scope *ast.Node) []*ast.Node {
		return coresyntaxast.ReferencesOf(identifier, scope, typeChecker)
	}
}

// True when the stored result is only null-checked and converted: any other use (save, instance
// methods, virtuals, passing it on) needs the hydrated Document.
func variableOnlyConvertedToPlain(declaration *ast.Node, referencesOf resultReferences) bool {
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	scope := tsx.FindAncestor(declaration, ast.IsBlock)
	if scope == nil {
		return false
	}
	references := referencesOf(declaration.Name(), scope)
	return slices.ContainsFunc(references, convertsToPlain) && !slices.ContainsFunc(references, func(reference *ast.Node) bool {
		return !convertsToPlain(reference) && !isPresenceCheck(reference)
	})
}

func hydratesOnlyToConvert(call *ast.Node, typeChecker *checker.Checker, referencesOf resultReferences) bool {
	chainEnd := requestnode2.HydratedMongooseRead(call, typeChecker)
	if chainEnd == nil {
		return false
	}
	awaited := queryloopsquery.AwaitedResult(chainEnd)
	if awaited == nil {
		return false
	}
	result := sharedmisc.OutermostExpression(awaited)
	if convertsToPlain(result) {
		return true
	}
	declaration := tsx.Parent(result)
	return ast.IsVariableDeclaration(declaration) && tsx.Unreparse(declaration.Initializer()) == result &&
		variableOnlyConvertedToPlain(declaration, referencesOf)
}

func checkHydrateForToObject(call *ast.Node, context *rule.Context, referencesOf resultReferences) {
	if !hydratesOnlyToConvert(call, context.Checker, referencesOf) || hasPlainOutputCustomization(call, context.Checker) {
		return
	}
	context.Report(call, hydrateRule,
		"This query hydrates Mongoose documents only to convert them to plain objects. Before using `.lean()`, verify that the output preserves field redactions and other schema or plugin transformations.", "", nil)
}

// MongoosePatternsCheck reports mongoose-aggregate-uncast-id and mongoose-hydrate-for-to-object.
func MongoosePatternsCheck(call *ast.Node, context *rule.Context) {
	checkMongoosePatterns(call, context, resultReferencesOf(context.Checker))
}

// The direct test masks getSymbolAtLocation for one identifier. ReferencesOf cannot
// establish any uses when that declaration's symbol is missing.
func replayResultReferences(typeChecker *checker.Checker, unresolved string) resultReferences {
	resolve := resultReferencesOf(typeChecker)
	return func(identifier, scope *ast.Node) []*ast.Node {
		if identifier.Text() == unresolved {
			return nil
		}
		return resolve(identifier, scope)
	}
}

func replayMongoosePatterns(context *rule.Context, arguments map[string]json.RawMessage) {
	var unresolved string
	if raw := arguments["unresolvedIdentifier"]; raw != nil {
		if err := json.Unmarshal(raw, &unresolved); err != nil {
			panic(err)
		}
	}
	referencesOf := replayResultReferences(context.Checker, unresolved)
	tsx.ForEachDescendant(context.File.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			checkMongoosePatterns(node, context, referencesOf)
		}
	})
}

func checkMongoosePatterns(call *ast.Node, context *rule.Context, referencesOf resultReferences) {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return
	}
	method := callee.Name().Text()
	if method == "aggregate" && isMongooseCall(call, context) {
		checkAggregateUncastId(call, context)
	} else if slices.Contains([]string{"find", "findOne", "findById"}, method) && isMongooseCall(call, context) {
		checkHydrateForToObject(call, context, referencesOf)
	}
}
