// Port of lib/performance/schema/mongoose-schema.ts.
package schemadrizzle

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/callsyntax"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/schema"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var mongoosePackages = []string{"mongoose"}
var keyMethods = map[string]string{"text": "text", "hashed": "hash", "2dsphere": "geo", "2d": "geo"}

// mongooseTableCache is the tableCache of this file.
var mongooseTableCache = newSchemaCache("schemadrizzle.mongoose.tableCache")

func isTrue(node *ast.Node) bool {
	return node != nil && node.Kind == ast.KindTrueKeyword
}

// collectionName is Mongoose's default collection name: lower-cased and pluralized.
func collectionName(modelName string) string {
	lower := jskit.ToLowerCase(modelName)
	// /[^aeiou]y$/: the character before the final y is not a vowel.
	lowerRunes := []rune(lower)
	if len(lowerRunes) > 1 && lowerRunes[len(lowerRunes)-1] == 'y' && !strings.ContainsRune("aeiou", lowerRunes[len(lowerRunes)-2]) {
		return lower[:len(lower)-1] + "ies"
	}
	for _, ending := range []string{"s", "x", "z", "ch", "sh"} {
		if strings.HasSuffix(lower, ending) {
			return lower + "es"
		}
	}
	return lower + "s"
}

func typeName(node *ast.Node) string {
	var value *ast.Node
	if node != nil {
		value = callsyntax.SkipOuterExpressions(node)
	}
	if value == nil {
		return "unknown"
	}
	if ast.IsIdentifier(value) {
		return jskit.ToLowerCase(value.Text())
	}
	if ast.IsPropertyAccessExpression(value) {
		return jskit.ToLowerCase(value.Name().Text())
	}
	if ast.IsArrayLiteralExpression(value) {
		return "array"
	}
	return "unknown"
}

func isIndexDirection(node *ast.Node) bool {
	if node == nil {
		return false
	}
	value := callsyntax.SkipOuterExpressions(node)
	if ast.IsNumericLiteral(value) {
		return value.Text() == "1"
	}
	return ast.IsPrefixUnaryExpression(value) &&
		value.AsPrefixUnaryExpression().Operator == ast.KindMinusToken &&
		ast.IsNumericLiteral(value.AsPrefixUnaryExpression().Operand) &&
		value.AsPrefixUnaryExpression().Operand.Text() == "1"
}

// keyMethodOf is `keyMethods[special] ?? special`.
func keyMethodOf(special string) string {
	if method, ok := keyMethods[special]; ok {
		return method
	}
	return special
}

// fieldIndex is the index a field's options declare; false when undefined.
func fieldIndex(name string, options *ast.Node, line int) (model.SchemaIndex, bool) {
	index := perfanalysis.ObjectProperty(options, "index")
	unique := isTrue(perfanalysis.ObjectProperty(options, "unique")) || isTrue(perfanalysis.ObjectProperty(index, "unique"))
	special, _ := perfanalysis.StringValue(index)
	if special != "" {
		method := keyMethodOf(special)
		return schema.CreateIndex(schema.IndexInit{Keys: []model.SchemaIndexKey{{Column: name}}, Method: method, Line: intPointer(line)}), true
	}
	// `index: 1` / `index: -1` name a direction, and `expires` makes a TTL index: both index the field.
	expires := perfanalysis.ObjectProperty(options, "expires") != nil
	if unique || isTrue(index) || isIndexDirection(index) || expires || (index != nil && ast.IsObjectLiteralExpression(index)) {
		partial := perfanalysis.ObjectProperty(index, "partialFilterExpression")
		var predicate *string
		if partial != nil {
			text := nodeText(partial)
			predicate = &text
		}
		return schema.CreateIndex(schema.IndexInit{Keys: []model.SchemaIndexKey{{Column: name}}, Unique: unique, Predicate: optionalText(predicate), Line: intPointer(line)}), true
	}
	if isTrue(perfanalysis.ObjectProperty(options, "text")) {
		method := "text"
		return schema.CreateIndex(schema.IndexInit{Keys: []model.SchemaIndexKey{{Column: name}}, Method: method, Line: intPointer(line)}), true
	}
	return model.SchemaIndex{}, false
}

func readFields(table *model.SchemaTable, definition *ast.Node, prefix string) {
	for _, property := range definition.Properties() {
		field, _ := perfanalysis.PropertyName(property)
		if field == "" || !ast.IsPropertyAssignment(property) {
			incomplete := false
			table.Complete = &incomplete
			continue
		}
		name := prefix + field
		value := callsyntax.SkipOuterExpressions(property.Initializer())
		// `tags: [{ type: String, index: true }]` indexes each array element.
		if ast.IsArrayLiteralExpression(value) && len(value.Elements()) == 1 {
			value = callsyntax.SkipOuterExpressions(value.Elements()[0])
		}
		var options *ast.Node
		if ast.IsObjectLiteralExpression(value) {
			options = value
		}
		// An object without `type` is a nested path; its own fields are not top-level columns.
		if options != nil && perfanalysis.ObjectProperty(options, "type") == nil {
			readFields(table, options, name+".")
			continue
		}
		var kind string
		if options != nil && perfanalysis.ObjectProperty(options, "enum") != nil {
			kind = "enum"
		} else if options != nil {
			kind = typeName(perfanalysis.ObjectProperty(options, "type"))
		} else {
			kind = typeName(value)
		}
		where := perfanalysis.Location(property.Name())
		table.Columns.Set(name, schema.CreateColumn(schema.ColumnInit{
			Name: name, Type: kind, File: where.File, Line: intPointer(where.Line), Column: intPointer(where.Column),
		}))
		if options != nil {
			if index, ok := fieldIndex(name, options, where.Line); ok {
				table.Indexes = append(table.Indexes, index)
			}
		}
	}
}

// schemaIndex: `{ tenantId: 1, createdAt: -1 }` -> keys; a text or geo key makes the whole index that method. False
// when undefined.
func schemaIndex(call *ast.Node) (model.SchemaIndex, bool) {
	arguments := tsx.Arguments(call)
	var spec *ast.Node
	if first := argumentAt(arguments, 0); first != nil {
		spec = callsyntax.SkipOuterExpressions(first)
	}
	if spec == nil || !ast.IsObjectLiteralExpression(spec) {
		return model.SchemaIndex{}, false
	}
	method := "btree"
	keys := []model.SchemaIndexKey{}
	allKeysDefined := true
	for _, property := range spec.Properties() {
		column, _ := perfanalysis.PropertyName(property)
		if column == "" || !ast.IsPropertyAssignment(property) {
			allKeysDefined = false
			continue
		}
		value := callsyntax.SkipOuterExpressions(property.Initializer())
		if special, _ := perfanalysis.StringValue(value); special != "" {
			method = keyMethodOf(special)
		}
		negative := ast.IsPrefixUnaryExpression(value) && value.AsPrefixUnaryExpression().Operator == ast.KindMinusToken
		if negative {
			keys = append(keys, model.SchemaIndexKey{Column: column, Direction: "desc"})
		} else {
			keys = append(keys, model.SchemaIndexKey{Column: column})
		}
	}
	if len(spec.Properties()) == 0 || !allKeysDefined {
		return model.SchemaIndex{}, false
	}
	var options *ast.Node
	if second := argumentAt(arguments, 1); second != nil {
		options = callsyntax.SkipOuterExpressions(second)
	}
	partial := perfanalysis.ObjectProperty(options, "partialFilterExpression")
	var predicate *string
	if partial != nil {
		text := nodeText(partial)
		predicate = &text
	}
	var name *string
	if value, ok := perfanalysis.StringValue(perfanalysis.ObjectProperty(options, "name")); ok {
		name = &value
	}
	return schema.CreateIndex(schema.IndexInit{
		Name:      optionalText(name),
		Keys:      keys,
		Unique:    isTrue(perfanalysis.ObjectProperty(options, "unique")),
		Method:    method,
		Predicate: optionalText(predicate),
		Line:      intPointer(perfanalysis.Location(call).Line),
	}), true
}

func applySchemaCall(table *model.SchemaTable, call *ast.Node) {
	if !ast.IsPropertyAccessExpression(call.Expression()) {
		return
	}
	method := call.Expression().Name().Text()
	if method == "index" {
		if index, ok := schemaIndex(call); ok {
			table.Indexes = append(table.Indexes, index)
		} else {
			incomplete := false
			table.Complete = &incomplete
		}
	} else if method == "add" {
		incomplete := false
		table.Complete = &incomplete
	} else if method == "plugin" {
		table.Plugins = true
	}
}

// readSchemaStatements reads fluent calls in the block declaring this schema. A same-named variable in another
// factory is a different schema.
func readSchemaStatements(table *model.SchemaTable, declaration *ast.Node, schemaName string) {
	scope := tsx.Parent(tsx.Parent(tsx.Parent(declaration)))
	if !ast.IsBlock(scope) && !ast.IsSourceFile(scope) {
		return
	}
	for _, statement := range tsx.Statements(scope) {
		if !ast.IsExpressionStatement(statement) {
			continue
		}
		calls := []*ast.Node{}
		receiver := callsyntax.SkipOuterExpressions(statement.Expression())
		for ast.IsCallExpression(receiver) && ast.IsPropertyAccessExpression(receiver.Expression()) {
			calls = append(calls, receiver)
			receiver = callsyntax.SkipOuterExpressions(receiver.Expression().Expression())
		}
		if !ast.IsIdentifier(receiver) || receiver.Text() != schemaName {
			continue
		}
		if len(calls) > 1 && anyNotIndexCall(calls) {
			continue
		}
		for position := len(calls) - 1; position >= 0; position-- {
			applySchemaCall(table, calls[position])
		}
	}
}

func anyNotIndexCall(calls []*ast.Node) bool {
	for _, call := range calls {
		if !ast.IsPropertyAccessExpression(call.Expression()) || call.Expression().Name().Text() != "index" {
			return true
		}
	}
	return false
}

func isExported(declaration *ast.Node) bool {
	parent := tsx.Parent(declaration)
	if parent == nil {
		return false
	}
	statement := tsx.Parent(parent)
	if statement == nil || !ast.IsVariableStatement(statement) || statement.Modifiers() == nil {
		return false
	}
	for _, modifier := range statement.Modifiers().Nodes {
		if modifier.Kind == ast.KindExportKeyword {
			return true
		}
	}
	return false
}

func buildTableMongoose(modelCall *ast.Node, typeChecker *checker.Checker) *model.SchemaTable {
	arguments := tsx.Arguments(modelCall)
	modelName, _ := perfanalysis.StringValue(argumentAt(arguments, 0))
	var schemaReference *ast.Node
	if second := argumentAt(arguments, 1); second != nil {
		schemaReference = callsyntax.SkipOuterExpressions(second)
	}
	if modelName == "" || schemaReference == nil || !ast.IsIdentifier(schemaReference) {
		return nil
	}
	construction := perfanalysis.InitializerOf(schemaReference, typeChecker)
	if construction == nil || !ast.IsNewExpression(construction) {
		return nil
	}
	if !declaredInPackage(construction.Expression(), typeChecker, mongoosePackages) {
		return nil
	}
	constructionArguments := tsx.Arguments(construction)
	var definition *ast.Node
	if first := argumentAt(constructionArguments, 0); first != nil {
		definition = callsyntax.SkipOuterExpressions(first)
	}
	if definition == nil || !ast.IsObjectLiteralExpression(definition) {
		return nil
	}
	var declaration *ast.Node
	if symbol := perfanalysis.ResolvedSymbol(schemaReference, typeChecker); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	var options *ast.Node
	if second := argumentAt(constructionArguments, 1); second != nil {
		options = callsyntax.SkipOuterExpressions(second)
	}
	where := perfanalysis.Location(declaration.Name())
	dbName, ok := perfanalysis.StringValue(argumentAt(arguments, 2))
	if !ok {
		dbName, ok = perfanalysis.StringValue(perfanalysis.ObjectProperty(options, "collection"))
	}
	if !ok {
		dbName = collectionName(modelName)
	}
	table := schema.CreateTable(schema.TableInit{
		Name:    modelName,
		DbName:  dbName,
		Dialect: "mongo",
		File:    where.File,
		Line:    intPointer(where.Line),
		Column:  intPointer(where.Column),
	})
	// An explicit empty collection name stays empty in the TypeScript; CreateTable would default it to the name.
	table.DbName = dbName
	table.Orm = model.SchemaOrmMongoose
	table.SchemaName = declaration.Name().Text()
	table.Complete = boolPointer(!isExported(declaration))
	table.Columns.Set("_id", schema.CreateColumn(schema.ColumnInit{Name: "_id", Type: "objectid"}))
	table.Indexes = append(table.Indexes, schema.CreateIndex(schema.IndexInit{Keys: []model.SchemaIndexKey{{Column: "_id"}}, Unique: true, Primary: true}))
	readFields(table, definition, "")
	timestamps := perfanalysis.ObjectProperty(options, "timestamps")
	if timestamps != nil && timestamps.Kind != ast.KindFalseKeyword {
		for _, name := range []string{"createdAt", "updatedAt"} {
			if !table.Columns.Has(name) {
				table.Columns.Set(name, schema.CreateColumn(schema.ColumnInit{Name: name, Type: "date"}))
			}
		}
	}
	readSchemaStatements(table, declaration, declaration.Name().Text())
	for index := range table.Indexes {
		table.Indexes[index].File = where.File
	}
	return table
}

// MongooseTableOf: `AuditLog` in `AuditLog.find(...)` -> the collection `mongoose.model('AuditLog', schema)`
// declares.
func MongooseTableOf(expression *ast.Node, checker *checker.Checker) *model.SchemaTable {
	var value *ast.Node
	if expression != nil {
		value = callsyntax.SkipOuterExpressions(expression)
	}
	if value == nil || (!ast.IsIdentifier(value) && !ast.IsPropertyAccessExpression(value)) {
		return nil
	}
	call := perfanalysis.InitializerOf(value, checker)
	if call == nil || !ast.IsCallExpression(call) {
		return nil
	}
	if name, ok := perfanalysis.CalleeName(call); !ok || name != "model" {
		return nil
	}
	if !declaredInPackage(call.Expression(), checker, mongoosePackages) {
		return nil
	}
	tables := tablesOf(mongooseTableCache, checker)
	if _, ok := tables[call]; !ok {
		tables[call] = buildTableMongoose(call, checker)
	}
	return tables[call]
}
