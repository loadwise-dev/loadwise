// The driver does not cast string operands to ObjectId. Infer the collection's ID type before
// checking its filters so that collections using string IDs stay quiet.
package ormdrizzle

import (
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const mongodbUncastIdRuleID = "mongodb-uncast-id"

var mongodbPackages = []string{"mongodb"}
var objectIdPackages = map[string]bool{"mongodb": true, "bson": true}
var logicalOperators = []string{"$and", "$or", "$nor"}

var mongodbUncastIdComparisonOperators = []string{"$eq", "$ne", "$in", "$nin"}

// Each cache holds what the checker resolved, which can change while the cached file does not.
var collectionOriginsByChecker = rule.NewKey[map[*ast.Node]*collectionOrigin]("R-rel-orm-drizzle.collectionOriginsByChecker")
var stableBindingsByChecker = rule.NewKey[map[*ast.Node]bool]("R-rel-orm-drizzle.stableBindingsByChecker")
var objectIdCollectionsByChecker = rule.NewKey[map[*ast.SourceFile]map[string]bool]("R-rel-orm-drizzle.objectIdCollectionsByChecker")

// Collection methods whose first argument is a filter.
var filterMethods = map[string]bool{
	"countDocuments":    true,
	"deleteMany":        true,
	"deleteOne":         true,
	"find":              true,
	"findOne":           true,
	"findOneAndDelete":  true,
	"findOneAndReplace": true,
	"findOneAndUpdate":  true,
	"replaceOne":        true,
	"updateMany":        true,
	"updateOne":         true,
}

// mongodbPackageCheck is `context.isPackageType` of the performance context (createPackageTypeChecker), once per file.
var mongodbPackageCheck = rule.NewKey[func(node *ast.Node, packages []string, typeNames []string) bool]("R-rel-orm-drizzle.mongodbPackageCheck")

// collectionOrigin is the TS `CollectionOrigin`.
type collectionOrigin struct {
	binding *ast.Node
	value   *ast.Node
}

// uncastOperand is the TS `UncastOperand`; exclusion is "" where TypeScript has undefined and array is false.
type uncastOperand struct {
	value     *ast.Node
	exclusion string
	array     bool
}

// valueOrFirstDeclaration is `symbol?.valueDeclaration ?? symbol?.declarations?.[0]`.
func valueOrFirstDeclaration(symbol *ast.Symbol) *ast.Node {
	if symbol == nil {
		return nil
	}
	if symbol.ValueDeclaration != nil {
		return symbol.ValueDeclaration
	}
	if len(symbol.Declarations) > 0 {
		return symbol.Declarations[0]
	}
	return nil
}

func localConstDeclaration(name *ast.Node, context *rule.Context) *ast.Node {
	declaration := valueOrFirstDeclaration(perfanalysis.ResolvedSymbol(name, context.Checker))
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !coresyntaxast.IsConstDeclaration(declaration) {
		return nil
	}
	if ast.GetSourceFileOfNode(declaration).FileName() == ast.GetSourceFileOfNode(name).FileName() {
		return declaration
	}
	return nil
}

// identifiersIn is IdentifiersByName(scope) of the TypeScript, which caches the map per scope node.
var identifiersByScope = rule.NewKey[map[*ast.Node]*jskit.Map[string, []*ast.Node]]("R-rel-orm-drizzle.identifiersByScope")

func identifiersIn(scope *ast.Node, context *rule.Context) *jskit.Map[string, []*ast.Node] {
	known := identifiersByScope.InProgram(context.Program, func() map[*ast.Node]*jskit.Map[string, []*ast.Node] {
		return map[*ast.Node]*jskit.Map[string, []*ast.Node]{}
	})
	if byName, ok := known[scope]; ok {
		return byName
	}
	byName := sharedmisc.IdentifiersByName(scope)
	known[scope] = byName
	return byName
}

// filterLiteral: a const binding does not freeze a filter or pipeline. Follow its literal only if the local binding is
// read once, so it cannot be passed or aliased before the query uses it.
func filterLiteral(expression *ast.Node, context *rule.Context) *ast.Node {
	value := skipOuterExpressions(expression)
	if !ast.IsIdentifier(value) {
		return value
	}
	declaration := localConstDeclaration(value, context)
	if declaration == nil || declaration.Initializer() == nil {
		return value
	}
	initializer := skipOuterExpressions(declaration.Initializer())
	if !ast.IsObjectLiteralExpression(initializer) && !ast.IsArrayLiteralExpression(initializer) {
		return value
	}

	statement := tsx.Parent(tsx.Parent(declaration))
	if !ast.IsVariableStatement(statement) {
		return value
	}
	scope := tsx.Parent(statement)
	if !ast.IsBlock(scope) &&
		(!ast.IsSourceFile(scope) || !ast.IsExternalModule(scope.AsSourceFile()) || ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport)) {
		return value
	}

	references, _ := identifiersIn(scope, context).Get(value.Text())
	for _, reference := range references {
		if reference == value || reference == declaration.Name() {
			continue
		}
		var symbol *ast.Symbol
		if parent := tsx.Parent(reference); ast.IsShorthandPropertyAssignment(parent) {
			symbol = context.Checker.GetShorthandAssignmentValueSymbol(parent)
		} else {
			symbol = perfanalysis.ResolvedSymbol(reference, context.Checker)
		}
		if valueOrFirstDeclaration(symbol) == declaration {
			return value
		}
	}
	return initializer
}

// effectiveFilterValue: later spreads or computed keys can replace an earlier filter property. Only use the value the
// object is known to supply; nil where TypeScript returns undefined.
func effectiveFilterValue(filter *ast.Node, key string) *ast.Node {
	property, unknown := coresyntaxast.EffectiveProperty(filter, key, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil || unknown {
		return nil
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name()
	}
	if ast.IsPropertyAssignment(property) {
		return property.Initializer()
	}
	return nil
}

func filterObject(expression *ast.Node, context *rule.Context) *ast.Node {
	if expression == nil {
		return nil
	}
	value := filterLiteral(expression, context)
	if ast.IsObjectLiteralExpression(value) {
		return value
	}
	return nil
}

// expandedElements is the generator `expandedElements`: the elements of the array literal in order, with a spread of a
// local array literal replaced by its elements.
func expandedElements(array *ast.Node, context *rule.Context, stopAtUnknownSpread bool) []*ast.Node {
	elements := array.Elements()
	pending := make([]*ast.Node, 0, len(elements))
	for index := len(elements) - 1; index >= 0; index-- {
		pending = append(pending, elements[index])
	}
	expanded := []*ast.Node{}
	for len(pending) > 0 {
		element := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if !ast.IsSpreadElement(element) {
			expanded = append(expanded, element)
			continue
		}
		source := filterLiteral(element.Expression(), context)
		if !ast.IsArrayLiteralExpression(source) {
			if stopAtUnknownSpread {
				return expanded
			}
			continue
		}
		sourceElements := source.Elements()
		for index := len(sourceElements) - 1; index >= 0; index-- {
			pending = append(pending, sourceElements[index])
		}
	}
	return expanded
}

// A later match can establish or consume collection-level ObjectId evidence
// only while _id still refers to the original document.
func preservesCollectionID(stage *ast.Node, context *rule.Context) bool {
	if stage == nil || len(stage.Properties()) != 1 {
		return false
	}
	property := stage.Properties()[0]
	name, known := coresyntaxast.StaticPropertyName(property.Name(), nil)
	if !known {
		return false
	}
	switch name {
	case "$match", "$sort", "$skip", "$limit", "$sample", "$redact":
		return true
	case "$lookup", "$graphLookup":
		lookup := filterObject(effectiveFilterValue(stage, name), context)
		if lookup == nil {
			return false
		}
		field := skipOuterExpressions(effectiveFilterValue(lookup, "as"))
		return field != nil && ast.IsStringLiteralLike(field) && field.Text() != "_id" && !strings.HasPrefix(field.Text(), "_id.")
	case "$unwind":
		path := skipOuterExpressions(effectiveFilterValue(stage, name))
		return path != nil && ast.IsStringLiteralLike(path) && path.Text() != "$_id" && !strings.HasPrefix(path.Text(), "$_id.")
	case "$set", "$addFields", "$project":
		projection := filterObject(effectiveFilterValue(stage, name), context)
		if projection == nil {
			return false
		}
		id, unknown := coresyntaxast.EffectiveProperty(projection, "_id", nil, 0)
		if unknown {
			return false
		}
		if id == nil {
			return true
		}
		if !ast.IsPropertyAssignment(id) {
			return false
		}
		value := skipOuterExpressions(id.Initializer())
		return ast.IsStringLiteralLike(value) && value.Text() == "$_id" ||
			name == "$project" && (value.Kind == ast.KindTrueKeyword || ast.IsNumericLiteral(value) && value.Text() == "1")
	}
	return false
}

// filtersOf lists the filter argument or the aggregate matches on original documents.
func filtersOf(call *ast.Node, method string, context *rule.Context) []*ast.Node {
	if method != "aggregate" && method != "insertOne" && method != "distinct" && !filterMethods[method] {
		return []*ast.Node{}
	}
	filterIndex := 0
	if method == "distinct" {
		filterIndex = 1
	}
	var first *ast.Node
	if filter := astkit.RawArgument(call, filterIndex); filter != nil {
		first = filterLiteral(filter, context)
	}
	if first == nil {
		return []*ast.Node{}
	}
	if method != "aggregate" {
		if ast.IsObjectLiteralExpression(first) {
			return []*ast.Node{first}
		}
		return []*ast.Node{}
	}
	if !ast.IsArrayLiteralExpression(first) {
		return []*ast.Node{}
	}

	filters := []*ast.Node{}
	for _, element := range expandedElements(first, context, true) {
		stage := filterObject(element, context)
		if !preservesCollectionID(stage, context) {
			break
		}
		if match := filterObject(effectiveFilterValue(stage, "$match"), context); match != nil {
			filters = append(filters, match)
		}
	}
	return filters
}

func mongodbUncastIdLogicalFilters(expression *ast.Node, context *rule.Context) []*ast.Node {
	if expression == nil {
		return []*ast.Node{}
	}
	branches := filterLiteral(expression, context)
	if !ast.IsArrayLiteralExpression(branches) {
		return []*ast.Node{}
	}
	filters := []*ast.Node{}
	for _, branch := range expandedElements(branches, context, false) {
		if filter := filterObject(branch, context); filter != nil {
			filters = append(filters, filter)
		}
	}
	return filters
}

func idValues(call *ast.Node, method string, context *rule.Context) []*ast.Node {
	filters := filtersOf(call, method, context)
	values := []*ast.Node{}
	for index := 0; index < len(filters); index++ {
		filter := filters[index]
		if value := effectiveFilterValue(filter, "_id"); value != nil {
			values = append(values, value)
		}
		if method == "insertOne" {
			continue
		}
		for _, operator := range logicalOperators {
			expression := effectiveFilterValue(filter, operator)
			filters = append(filters, mongodbUncastIdLogicalFilters(expression, context)...)
		}
	}
	return values
}

func bindingDeclaration(expression *ast.Node, context *rule.Context) *ast.Node {
	if !ast.IsIdentifier(expression) {
		return nil
	}
	return valueOrFirstDeclaration(perfanalysis.ResolvedSymbol(expression, context.Checker))
}

// bindingKey: a name stands for its declaration, so same-named bindings in other scopes stay apart. The offset only
// tells declarations of one file apart, so the byte position stands for the UTF-16 one.
func bindingKey(expression *ast.Node, context *rule.Context) string {
	if declaration := bindingDeclaration(expression, context); declaration != nil {
		return "binding:" + ast.GetSourceFileOfNode(declaration).FileName() + ":" + strconv.Itoa(declaration.Pos())
	}
	return "text:" + context.NodeText(expression)
}

// constOrigin follows immutable aliases once per declaration. A cycle provides no source identity.
func constOrigin(expression *ast.Node, context *rule.Context) *collectionOrigin {
	value := skipOuterExpressions(expression)
	binding := value
	seen := map[*ast.Node]bool{}
	aliases := []*ast.Node{}
	collectionOrigins := collectionOriginsByChecker.InProgram(context.Program, func() map[*ast.Node]*collectionOrigin {
		return map[*ast.Node]*collectionOrigin{}
	})
	for ast.IsIdentifier(value) {
		declaration := localConstDeclaration(value, context)
		if declaration == nil || declaration.Initializer() == nil || !ast.IsIdentifier(declaration.Name()) {
			break
		}
		if seen[declaration] {
			return &collectionOrigin{binding: expression, value: expression}
		}
		if known := collectionOrigins[declaration]; known != nil {
			for _, alias := range aliases {
				collectionOrigins[alias] = known
			}
			return known
		}
		seen[declaration] = true
		aliases = append(aliases, declaration)
		binding = declaration.Name()
		value = skipOuterExpressions(declaration.Initializer())
	}
	origin := &collectionOrigin{binding: binding, value: value}
	for _, alias := range aliases {
		collectionOrigins[alias] = origin
	}
	return origin
}

func assignmentTargetDeclaration(reference *ast.Node, context *rule.Context) *ast.Node {
	parent := tsx.Parent(reference)
	if ast.IsShorthandPropertyAssignment(parent) && parent.Name() == reference {
		if !ast.IsAssignmentTarget(reference) && !ast.IsAssignmentTarget(parent) {
			return nil
		}
		symbol := context.Checker.GetShorthandAssignmentValueSymbol(parent)
		if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
			symbol = context.Checker.GetAliasedSymbol(symbol)
		}
		return valueOrFirstDeclaration(symbol)
	}
	if ast.IsAssignmentTarget(reference) {
		return bindingDeclaration(reference, context)
	}
	return nil
}

func stableDatabaseBinding(database *ast.Node, context *rule.Context) bool {
	if !ast.IsIdentifier(database) {
		return false
	}
	declaration := bindingDeclaration(database, context)
	if declaration == nil {
		return false
	}
	if ast.IsVariableDeclaration(declaration) && coresyntaxast.IsConstDeclaration(declaration) {
		return true
	}
	if !ast.IsVariableDeclaration(declaration) && !ast.IsParameterDeclaration(declaration) {
		return false
	}
	file := ast.GetSourceFileOfNode(database)
	if ast.GetSourceFileOfNode(declaration) != file {
		return false
	}
	stableDatabaseBindings := stableBindingsByChecker.InProgram(context.Program, func() map[*ast.Node]bool {
		return map[*ast.Node]bool{}
	})
	if known, ok := stableDatabaseBindings[declaration]; ok {
		return known
	}
	references, _ := identifiersIn(file.AsNode(), context).Get(database.Text())
	stable := true
	for _, reference := range references {
		if assignmentTargetDeclaration(reference, context) == declaration {
			stable = false
			break
		}
	}
	stableDatabaseBindings[declaration] = stable
	return stable
}

// collectionKey: share evidence across collection calls only when their database handle is stable. A const collection
// that captured a mutable database still has an identity of its own.
func collectionKey(receiver *ast.Node, context *rule.Context) string {
	origin := constOrigin(receiver, context)
	binding, value := origin.binding, origin.value
	if ast.IsCallExpression(value) && ast.IsPropertyAccessExpression(tsx.Unreparse(value.Expression())) {
		callee := tsx.Unreparse(value.Expression())
		name, hasName := "", false
		if callee.Name().Text() == "collection" {
			name, hasName = perfanalysis.StringValue(astkit.RawArgument(value, 0))
		}
		if hasName {
			database := constOrigin(callee.Expression(), context)
			var stable *ast.Node
			if stableDatabaseBinding(database.value, context) {
				stable = database.value
			} else if stableDatabaseBinding(database.binding, context) {
				stable = database.binding
			}
			if stable != nil {
				return "collection:" + bindingKey(stable, context) + ":" + name
			}
			if !ast.IsIdentifier(binding) {
				return "collection-call:" + strconv.Itoa(context.Start(value))
			}
		}
	}
	return bindingKey(binding, context)
}

func isObjectIdType(node *ast.Node, context *rule.Context) bool {
	symbol := context.Checker.GetTypeAtLocation(node).Symbol()
	if symbol == nil || symbol.Name != "ObjectId" {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if packageName, _ := perfanalysis.PackageOf(declaration); objectIdPackages[packageName] {
			return true
		}
	}
	return false
}

func containsObjectId(node *ast.Node, context *rule.Context) bool {
	value := node
	if ast.IsExpression(node) {
		value = skipOuterExpressions(node)
	}
	if ast.IsCallExpression(value) || ast.IsNewExpression(value) {
		return isObjectIdType(value, context)
	}
	if ast.IsArrayLiteralExpression(value) {
		for _, element := range value.Elements() {
			if !ast.IsSpreadElement(element) && containsObjectId(element, context) {
				return true
			}
		}
		return false
	}
	if ast.IsConditionalExpression(value) {
		conditional := value.AsConditionalExpression()
		return containsObjectId(conditional.WhenTrue, context) || containsObjectId(conditional.WhenFalse, context)
	}
	if ast.IsBinaryExpression(value) {
		binary := value.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		if operator == ast.KindQuestionQuestionToken || operator == ast.KindBarBarToken || operator == ast.KindAmpersandAmpersandToken {
			return containsObjectId(binary.Left, context) || containsObjectId(binary.Right, context)
		}
	}
	return false
}

func idHasObjectIdEvidence(expression *ast.Node, context *rule.Context) bool {
	value := skipOuterExpressions(expression)
	if !ast.IsObjectLiteralExpression(value) {
		return containsObjectId(value, context)
	}
	for _, operator := range mongodbUncastIdComparisonOperators {
		if operand := effectiveFilterValue(value, operator); operand != nil && containsObjectId(operand, context) {
			return true
		}
	}
	return false
}

// collectionsWithObjectIds lists the collections that some `_id` filter or inserted document in the file builds with
// ObjectId.
func collectionsWithObjectIds(sourceFile *ast.SourceFile, context *rule.Context) map[string]bool {
	objectIdCollections := objectIdCollectionsByChecker.InProgram(context.Program, func() map[*ast.SourceFile]map[string]bool {
		return map[*ast.SourceFile]map[string]bool{}
	})
	if known, ok := objectIdCollections[sourceFile]; ok {
		return known
	}
	keys := map[string]bool{}
	tsx.ForEachDescendant(sourceFile.AsNode(), func(node *ast.Node) {
		if !ast.IsCallExpression(node) {
			return
		}
		callee := tsx.Unreparse(node.Expression())
		method, known := coresyntaxast.StaticMemberName(callee)
		if !known {
			return
		}
		for _, value := range idValues(node, method, context) {
			if idHasObjectIdEvidence(value, context) {
				keys[collectionKey(callee.Expression(), context)] = true
				break
			}
		}
	})
	objectIdCollections[sourceFile] = keys
	return keys
}

// typeArguments is `checker.getTypeArguments(type)` for any type: TypeScript answers an empty list for a type that is
// not a type reference, where typescript-go's method needs a reference.
func typeArguments(typ *checker.Type, typeChecker *checker.Checker) []*checker.Type {
	if typ.Flags()&checker.TypeFlagsObject == 0 || typ.ObjectFlags()&checker.ObjectFlagsReference == 0 || typ.Target() == nil {
		return nil
	}
	return typeChecker.GetTypeArguments(typ)
}

// schemaDeclaresObjectId: `Collection<{ _id: ObjectId }>`: the schema type argument declares an ObjectId `_id`.
func schemaDeclaresObjectId(receiver *ast.Node, context *rule.Context) bool {
	schemaArguments := typeArguments(context.Checker.GetTypeAtLocation(receiver), context.Checker)
	if len(schemaArguments) == 0 {
		return false
	}
	property := context.Checker.GetPropertyOfType(schemaArguments[0], "_id")
	if property == nil || property.ValueDeclaration == nil {
		return false
	}
	typeNode := perfanalysis.DeclaredTypeOf(property.ValueDeclaration)
	return typeNode != nil && isObjectIdType(typeNode, context)
}

// isStringVariable: a string-typed variable or expression; literals are left alone since a collection can hold a few
// documents with fixed string ids.
func isStringVariable(value *ast.Node, context *rule.Context) bool {
	inner := skipOuterExpressions(value)
	if ast.IsStringLiteralLike(inner) || ast.IsTemplateExpression(inner) {
		return false
	}
	return context.Checker.GetTypeAtLocation(inner).Flags()&checker.TypeFlagsString != 0
}

// isStringArrayVariable: a mutable or readonly string array, such as the operand of `{ $in: ids }`.
func isStringArrayVariable(value *ast.Node, context *rule.Context) bool {
	inner := skipOuterExpressions(value)
	if ast.IsArrayLiteralExpression(inner) {
		return false
	}
	arrayType := context.Checker.GetTypeAtLocation(inner)
	if !context.Checker.IsArrayType(arrayType) {
		return false
	}
	elements := typeArguments(arrayType, context.Checker)
	return len(elements) > 0 && elements[0].Flags()&checker.TypeFlagsString != 0
}

// uncastOperands lists the string operands an `_id` value compares against: the value itself, `$eq`/`$ne` operands, and
// `$in`/`$nin` elements or `string[]` operands.
func uncastOperands(value *ast.Node, context *rule.Context) []uncastOperand {
	inner := skipOuterExpressions(value)
	if !ast.IsObjectLiteralExpression(inner) {
		if isStringVariable(value, context) {
			return []uncastOperand{{value: value}}
		}
		return []uncastOperand{}
	}
	operands := []uncastOperand{}
	for _, operator := range mongodbUncastIdComparisonOperators {
		operand := effectiveFilterValue(inner, operator)
		if operand == nil {
			continue
		}
		operands = appendOperatorOperands(operands, operator, operand, context)
	}
	return operands
}

// appendOperatorOperands adds the string operands of one comparison operator.
func appendOperatorOperands(operands []uncastOperand, operator string, operand *ast.Node, context *rule.Context) []uncastOperand {
	if operator == "$eq" || operator == "$ne" {
		if isStringVariable(operand, context) {
			exclusion := ""
			if operator == "$ne" {
				exclusion = operator
			}
			operands = append(operands, uncastOperand{value: operand, exclusion: exclusion})
		}
		return operands
	}
	exclusion := ""
	if operator == "$nin" {
		exclusion = operator
	}
	list := skipOuterExpressions(operand)
	if ast.IsArrayLiteralExpression(list) {
		for _, element := range expandedElements(list, context, false) {
			if isStringVariable(element, context) {
				operands = append(operands, uncastOperand{value: element, exclusion: exclusion})
			}
		}
		return operands
	}
	if isStringArrayVariable(operand, context) {
		operands = append(operands, uncastOperand{value: operand, exclusion: exclusion, array: true})
	}
	return operands
}

func comparisonMessage(operand uncastOperand) string {
	if operand.exclusion == "$ne" {
		return "The MongoDB driver does not cast strings to ObjectId. The string operand of `$ne` does not exclude the corresponding ObjectId `_id`. Convert it with `new ObjectId(id)`."
	}
	if operand.exclusion == "$nin" {
		return "The MongoDB driver does not cast strings to ObjectId. String operands of `$nin` do not exclude the corresponding ObjectId `_id` values. Convert each string element with `new ObjectId(id)`."
	}
	if operand.array {
		return "The MongoDB driver does not cast strings to ObjectId. String elements of this array cannot match ObjectId `_id` values. Convert each string element with `new ObjectId(id)`."
	}
	return "The MongoDB driver does not cast strings to ObjectId. This string operand cannot match an ObjectId `_id` in the comparison. Convert the string with `new ObjectId(id)`."
}

func MongodbUncastIdCheck(call *ast.Node, context *rule.Context) {
	callee := tsx.Unreparse(call.Expression())
	method, _ := coresyntaxast.StaticMemberName(callee)
	if method != "aggregate" && method != "distinct" && !filterMethods[method] {
		return
	}
	values := []uncastOperand{}
	for _, value := range idValues(call, method, context) {
		values = append(values, uncastOperands(value, context)...)
	}
	if len(values) == 0 {
		return
	}
	receiver := callee.Expression()
	isPackageType := mongodbPackageCheck.InFile(context, func() func(node *ast.Node, packages []string, typeNames []string) bool {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	if !isPackageType(receiver, mongodbPackages, []string{"Collection"}) {
		return
	}
	objectIds := schemaDeclaresObjectId(receiver, context) ||
		collectionsWithObjectIds(ast.GetSourceFileOfNode(call), context)[collectionKey(receiver, context)]
	if !objectIds {
		return
	}
	for _, operand := range values {
		context.Report(operand.value, mongodbUncastIdRuleID, comparisonMessage(operand), "", nil)
	}
}
