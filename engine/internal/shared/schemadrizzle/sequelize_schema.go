package schemadrizzle

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type columnSource struct {
	name string
	// dbName is nil when undefined.
	dbName *string
	typ    string
	node   *ast.Node
}

var sequelizePackages = []string{"sequelize", "sequelize-typescript", "@sequelize/core"}

// sequelizeTableCache is the tableCache of this file.
var sequelizeTableCache = newSchemaCache("schemadrizzle.sequelize.tableCache")

// indexGroupKey is the `string | symbol` key of the index groups: a name, or the unique symbol of an unnamed index.
type indexGroupKey struct {
	name string
	// symbol is 0 for a name and the number of the symbol otherwise.
	symbol int
}

// indexGroups is the `Map<string | symbol, SchemaIndex>` of the readers: indexes in declaration order.
type indexGroups struct {
	indexes *jskit.Map[indexGroupKey, *model.SchemaIndex]
	symbols int
}

func newIndexGroups() *indexGroups {
	return &indexGroups{indexes: jskit.NewMap[indexGroupKey, *model.SchemaIndex]()}
}

// keyFor is `name ?? Symbol(...)`: a fresh symbol when the name is undefined.
func (groups *indexGroups) keyFor(name string, hasName bool) indexGroupKey {
	if hasName {
		return indexGroupKey{name: name}
	}
	groups.symbols++
	return indexGroupKey{symbol: groups.symbols}
}

// asciiLower is the case folding of a JavaScript /i flag for the ASCII letters these patterns name.
func asciiLower(text string) string {
	return strings.Map(func(character rune) rune {
		if character >= 'A' && character <= 'Z' {
			return character + ('a' - 'A')
		}
		return character
	}, text)
}

// pluralize: Sequelize's default table name is the pluralized model name.
func pluralize(name string) string {
	folded := asciiLower(name)
	foldedRunes := []rune(folded)
	// /[^aeiou]y$/i
	if len(foldedRunes) > 1 && foldedRunes[len(foldedRunes)-1] == 'y' && !strings.ContainsRune("aeiou", foldedRunes[len(foldedRunes)-2]) {
		return name[:len(name)-1] + "ies"
	}
	// /(?:s|x|z|ch|sh)$/i
	for _, ending := range []string{"s", "x", "z", "ch", "sh"} {
		if strings.HasSuffix(folded, ending) {
			return name + "es"
		}
	}
	return name + "s"
}

// hasGetterOption: whether the attribute options may define `get`. A spread this checker cannot read may supply a
// getter, so it counts as one: the SQL advice then stays behind the demonstrated `raw: true` read.
func hasGetterOption(options *ast.Node) bool {
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return false
	}
	for _, property := range options.Properties() {
		if ast.IsSpreadAssignment(property) {
			return true
		}
		if !(ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property) || ast.IsMethodDeclaration(property)) {
			continue
		}
		if name, _ := perfanalysis.PropertyName(property); name != "get" {
			continue
		}
		if !ast.IsPropertyAssignment(property) ||
			(property.Initializer().Kind != ast.KindUndefinedKeyword && property.Initializer().Kind != ast.KindNullKeyword) {
			return true
		}
	}
	return false
}

// dataTypeName: `DataType.BOOLEAN`, `DataTypes.ENUM('a')` or `{ type: DataType.BOOLEAN }`; false when undefined.
func dataTypeName(node *ast.Node) (string, bool) {
	var value *ast.Node
	if node != nil {
		value = callsyntax.SkipOuterExpressions(node)
	}
	if value != nil && ast.IsObjectLiteralExpression(value) {
		value = perfanalysis.ObjectProperty(value, "type")
	}
	if value != nil && ast.IsCallExpression(value) {
		value = callsyntax.SkipOuterExpressions(value.Expression())
	}
	if value != nil && ast.IsPropertyAccessExpression(value) {
		return jskit.ToLowerCase(value.Name().Text()), true
	}
	return "", false
}

func columnKind(typeName string, hasTypeName bool) string {
	if hasTypeName && typeName == "boolean" {
		return "boolean"
	}
	if hasTypeName && typeName == "enum" {
		return "enum"
	}
	if hasTypeName {
		return typeName
	}
	return "unknown"
}

// indexKeys: `['a', { name: 'b', order: 'DESC' }, { attribute: 'c' }]` -> index keys; false when any is unreadable.
func indexKeys(fields *ast.Node, operator string, hasOperator bool) ([]model.SchemaIndexKey, bool) {
	if fields == nil {
		return nil, false
	}
	value := callsyntax.SkipOuterExpressions(fields)
	if !ast.IsArrayLiteralExpression(value) || len(value.Elements()) == 0 {
		return nil, false
	}
	keys := []model.SchemaIndexKey{}
	allDefined := true
	for _, element := range value.Elements() {
		item := callsyntax.SkipOuterExpressions(element)
		column, ok := perfanalysis.StringValue(item)
		if !ok {
			nameProperty := perfanalysis.ObjectProperty(item, "name")
			if nameProperty == nil {
				nameProperty = perfanalysis.ObjectProperty(item, "attribute")
			}
			column, ok = perfanalysis.StringValue(nameProperty)
		}
		if !ok {
			allDefined = false
			continue
		}
		key := model.SchemaIndexKey{Column: column}
		if order, _ := perfanalysis.StringValue(perfanalysis.ObjectProperty(item, "order")); order != "" {
			key.Direction = jskit.ToLowerCase(order)
		}
		opclass, hasOpclass := perfanalysis.StringValue(perfanalysis.ObjectProperty(item, "operator"))
		if !hasOpclass && hasOperator {
			opclass = operator
		}
		if opclass != "" {
			key.Opclass = opclass
		}
		keys = append(keys, key)
	}
	return keys, allDefined
}

// optionIndex is nil-less: false when undefined.
func optionIndex(entry *ast.Node, line int) (model.SchemaIndex, bool) {
	value := callsyntax.SkipOuterExpressions(entry)
	if !ast.IsObjectLiteralExpression(value) {
		return model.SchemaIndex{}, false
	}
	operator, hasOperator := perfanalysis.StringValue(perfanalysis.ObjectProperty(value, "operator"))
	keys, keysReadable := indexKeys(perfanalysis.ObjectProperty(value, "fields"), operator, hasOperator)
	typeText, hasType := perfanalysis.StringValue(perfanalysis.ObjectProperty(value, "type"))
	typeName := ""
	if hasType {
		typeName = jskit.ToLowerCase(typeText)
	}
	if !keysReadable || (typeName != "" && typeName != "unique" && typeName != "fulltext" && typeName != "spatial") {
		return model.SchemaIndex{}, false
	}
	usingNode := perfanalysis.ObjectProperty(value, "using")
	if usingNode == nil {
		usingNode = perfanalysis.ObjectProperty(value, "method")
	}
	using, hasUsing := perfanalysis.StringValue(usingNode)
	where := perfanalysis.ObjectProperty(value, "where")
	var method string
	if typeName == "fulltext" || typeName == "spatial" {
		method = typeName
	} else if hasUsing {
		method = jskit.ToLowerCase(using)
	} else {
		method = "btree"
	}
	var predicate *string
	if where != nil {
		predicate = stringPointer(nodeText(where))
	}
	var name *string
	if value, ok := perfanalysis.StringValue(perfanalysis.ObjectProperty(value, "name")); ok {
		name = &value
	}
	index := schema.CreateIndex(schema.IndexInit{
		Name:      optionalText(name),
		Keys:      keys,
		Unique:    isTrue(perfanalysis.ObjectProperty(value, "unique")) || typeName == "unique",
		Method:    method,
		Predicate: optionalText(predicate),
		Line:      intPointer(line),
	})
	// An empty `using` stays empty in the TypeScript; CreateIndex would default it to btree.
	index.Method = method
	index.Source = "indexes"
	return index, true
}

// addColumnUnique: a named unique constraint spans all attributes that use that name, in declaration order.
func addColumnUnique(groups *indexGroups, column *model.SchemaColumn, option *ast.Node) {
	name, hasName := perfanalysis.StringValue(option)
	if name == "" && !isTrue(option) {
		return
	}
	key := groups.keyFor(name, hasName)
	index, found := groups.indexes.Get(key)
	if !found {
		created := schema.CreateIndex(schema.IndexInit{Name: name, Keys: []model.SchemaIndexKey{}, Unique: true, Line: column.Line})
		index = &created
		if name != "" {
			index.Source = "unique"
		} else {
			index.Source = "unique: true"
		}
		index.Constraint = true
		groups.indexes.Set(key, index)
	}
	index.Keys = append(index.Keys, model.SchemaIndexKey{Column: column.Name})
}

// indexesOption is the value of the `indexes` option, through spreads of constant objects. unreadable is true for
// options held in a variable or merged from another spread, which can declare indexes this reader cannot see.
func indexesOption(argument *ast.Node, typeChecker *checker.Checker) (indexes *ast.Node, unreadable bool) {
	if argument == nil {
		return nil, false
	}
	options := argumentObject(argument)
	if options == nil {
		return nil, true
	}
	property, unknown := coresyntaxast.EffectiveProperty(options, "indexes", &coresyntaxast.EffectivePropertyOptions{
		ResolveSpread: func(spread *ast.Node) *ast.Node {
			return sharedmisc.ConstInitializer(spread, typeChecker)
		},
	}, 0)
	if property == nil {
		return nil, unknown
	}
	if !ast.IsPropertyAssignment(property) {
		return nil, true
	}
	value := callsyntax.SkipOuterExpressions(property.Initializer())
	return value, !ast.IsArrayLiteralExpression(value)
}

// applyOptions reads the model options shared by @Table({...}), Model.init(attrs, {...}) and
// sequelize.define(name, attrs, {...}). argument is nil when the call passes none.
func applyOptions(table *model.SchemaTable, argument *ast.Node, modelName string, typeChecker *checker.Checker) {
	options := argumentObject(argument)
	explicit, hasExplicit := perfanalysis.StringValue(perfanalysis.ObjectProperty(options, "tableName"))
	frozen := isTrue(perfanalysis.ObjectProperty(options, "freezeTableName"))
	if hasExplicit {
		table.DbName = explicit
	} else if frozen {
		table.DbName = modelName
	} else {
		table.DbName = pluralize(modelName)
	}
	if schemaName, _ := perfanalysis.StringValue(perfanalysis.ObjectProperty(options, "schema")); schemaName != "" {
		table.DbName = schemaName + "." + table.DbName
	}
	table.Underscored = isTrue(perfanalysis.ObjectProperty(options, "underscored"))
	timestamps := perfanalysis.ObjectProperty(options, "timestamps")
	extraColumns := []string{"createdAt", "updatedAt"}
	if timestamps != nil && timestamps.Kind == ast.KindFalseKeyword {
		extraColumns = []string{}
	}
	if isTrue(perfanalysis.ObjectProperty(options, "paranoid")) {
		extraColumns = append(extraColumns, "deletedAt")
	}
	table.ImplicitColumns = extraColumns
	indexes, unreadable := indexesOption(argument, typeChecker)
	if unreadable {
		table.Complete = boolPointer(false)
		return
	}
	if indexes == nil {
		return
	}
	for _, entry := range indexes.Elements() {
		if index, ok := optionIndex(entry, perfanalysis.Location(entry).Line); ok {
			table.Indexes = append(table.Indexes, index)
		} else {
			table.Complete = boolPointer(false)
		}
	}
}

func addColumn(table *model.SchemaTable, source columnSource) *model.SchemaColumn {
	where := perfanalysis.Location(source.node)
	dbName := source.name
	if source.dbName != nil {
		dbName = *source.dbName
	}
	column := schema.CreateColumn(schema.ColumnInit{
		Name:   source.name,
		DbName: dbName,
		Type:   source.typ,
		File:   where.File,
		Line:   intPointer(where.Line),
		Column: intPointer(where.Column),
	})
	// An explicit empty `field` stays empty in the TypeScript; CreateColumn would default it to the name.
	column.DbName = dbName
	table.Columns.Set(source.name, column)
	return column
}

func finishTable(table *model.SchemaTable) *model.SchemaTable {
	schema.MergePrimaryKeys(table)
	for _, name := range table.ImplicitColumns {
		if !table.Columns.Has(name) {
			table.Columns.Set(name, schema.CreateColumn(schema.ColumnInit{Name: name, DbName: name, Type: "date"}))
		}
	}
	table.ImplicitColumns = nil
	hasPrimary := false
	for _, index := range table.Indexes {
		if index.Primary {
			hasPrimary = true
			break
		}
	}
	if !hasPrimary {
		if !table.Columns.Has("id") {
			table.Columns.Set("id", schema.CreateColumn(schema.ColumnInit{Name: "id", DbName: "id", Type: "integer"}))
		}
		table.Indexes = append(table.Indexes, schema.CreateIndex(schema.IndexInit{Keys: []model.SchemaIndexKey{{Column: "id"}}, Unique: true, Primary: true}))
	}
	if table.Underscored {
		for _, column := range table.Columns.Values() {
			if column.DbName == column.Name {
				column.DbName = system.SnakeCase(column.Name)
			}
		}
	}
	table.Underscored = false
	for index := range table.Indexes {
		if table.Indexes[index].File == "" {
			table.Indexes[index].File = table.File
		}
	}
	return table
}

func newTable(nameNode *ast.Node, modelName string) *model.SchemaTable {
	where := perfanalysis.Location(nameNode)
	table := schema.CreateTable(schema.TableInit{Name: modelName, File: where.File, Line: intPointer(where.Line), Column: intPointer(where.Column)})
	table.Orm = model.SchemaOrmSequelize
	table.Complete = boolPointer(true)
	return table
}

// decoratorIndex reads sequelize-typescript's `@Index`, `@Index('name')` or `@Index({ name, unique })`; one name across
// properties is one index.
func decoratorIndex(groups *indexGroups, decorator *model.DecoratorCall, column string, unique bool, line *int) {
	var options *ast.Node
	if argument := argumentAt(decorator.Args, 0); argument != nil {
		options = callsyntax.SkipOuterExpressions(argument)
	}
	name, hasName := perfanalysis.StringValue(options)
	if !hasName {
		name, hasName = perfanalysis.StringValue(perfanalysis.ObjectProperty(options, "name"))
	}
	key := groups.keyFor(name, hasName)
	index, found := groups.indexes.Get(key)
	if !found {
		isUnique := unique || isTrue(perfanalysis.ObjectProperty(options, "unique"))
		var indexName *string
		if hasName {
			indexName = &name
		}
		created := schema.CreateIndex(schema.IndexInit{Name: optionalText(indexName), Keys: []model.SchemaIndexKey{}, Unique: isUnique, Line: line})
		index = &created
		// The source tells apart an `@Index` and a `@Unique` on one column, which report on the same line.
		index.Source = "@" + decorator.Name
		if unique {
			index.Constraint = true
		}
		groups.indexes.Set(key, index)
	}
	using := perfanalysis.ObjectProperty(options, "using")
	if using == nil {
		using = perfanalysis.ObjectProperty(options, "method")
	}
	if using != nil {
		if value, ok := perfanalysis.StringValue(using); ok {
			index.Method = jskit.ToLowerCase(value)
		} else {
			index.Method = "unknown"
		}
	}
	if where := perfanalysis.ObjectProperty(options, "where"); where != nil {
		index.Predicate = nodeText(where)
	}
	index.Keys = append(index.Keys, model.SchemaIndexKey{Column: column})
}

// hidesColumnOptions: `@Column(options)` can declare a unique constraint; `@Column(DataType.STRING)` and
// `@Column(STRING)` only name the type.
func hidesColumnOptions(argument *ast.Node, typeChecker *checker.Checker) bool {
	return argument != nil && ast.IsIdentifier(argument) && !declaredInPackage(argument, typeChecker, sequelizePackages)
}

func readDecoratedProperty(table *model.SchemaTable, member *ast.Node, groups *indexGroups, typeChecker *checker.Checker) {
	if !ast.IsPropertyDeclaration(member) || member.Name() == nil || !ast.IsIdentifier(member.Name()) {
		return
	}
	decorators := []*model.DecoratorCall{}
	for _, decoratorNode := range perfanalysis.DecoratorsOf(member) {
		decorator := perfanalysis.DecoratorCall(decoratorNode)
		if decorator != nil && declaredInPackage(decorator.Callee, typeChecker, sequelizePackages) {
			decorators = append(decorators, decorator)
		}
	}
	columnDecorator := findDecorator(decorators, func(decorator *model.DecoratorCall) bool { return decorator.Name == "Column" })
	if columnDecorator == nil {
		return
	}
	name := member.Name().Text()
	var options *ast.Node
	if first := argumentAt(columnDecorator.Args, 0); first != nil {
		options = callsyntax.SkipOuterExpressions(first)
	}
	typeName, hasTypeName := dataTypeName(options)
	if declared := tsx.DeclaredType(member); !hasTypeName && declared != nil && declared.Kind == ast.KindBooleanKeyword {
		typeName, hasTypeName = "boolean", true
	}
	var dbName *string
	if value, ok := perfanalysis.StringValue(perfanalysis.ObjectProperty(options, "field")); ok {
		dbName = &value
	}
	column := addColumn(table, columnSource{name: name, dbName: dbName, typ: columnKind(typeName, hasTypeName), node: member.Name()})
	if hasGetterOption(options) {
		column.Getter = true
	}
	line := column.Line
	hasPrimaryDecorator := false
	for _, decorator := range decorators {
		if decorator.Name == "PrimaryKey" {
			hasPrimaryDecorator = true
		}
	}
	if hasPrimaryDecorator || isTrue(perfanalysis.ObjectProperty(options, "primaryKey")) {
		table.Indexes = append(table.Indexes, schema.CreateIndex(schema.IndexInit{Keys: []model.SchemaIndexKey{{Column: name}}, Unique: true, Primary: true, Line: line}))
	}
	if hidesColumnOptions(options, typeChecker) {
		table.Complete = boolPointer(false)
	} else {
		readUniqueOption(table, groups, column, argumentObject(options))
	}
	for _, decorator := range decorators {
		if decorator.Name == "Index" || decorator.Name == "Unique" {
			decoratorIndex(groups, decorator, name, decorator.Name == "Unique", line)
		} else if decorator.Name == "ForeignKey" {
			var target *ast.Node
			if first := argumentAt(decorator.Args, 0); first != nil {
				target = callsyntax.SkipOuterExpressions(first)
			}
			var body *ast.Node
			if target != nil && ast.IsArrowFunction(target) {
				body = callsyntax.SkipOuterExpressions(target.Body())
			}
			targetTable := ""
			if body != nil && ast.IsIdentifier(body) {
				targetTable = body.Text()
			}
			column.ForeignKey = &model.ColumnForeignKey{Table: targetTable, Column: "id"}
		}
	}
}

func tableDecorator(declaration *ast.Node, typeChecker *checker.Checker) *model.DecoratorCall {
	for _, decoratorNode := range perfanalysis.DecoratorsOf(declaration) {
		decorator := perfanalysis.DecoratorCall(decoratorNode)
		if decorator != nil && decorator.Name == "Table" &&
			declaredInPackage(decorator.Callee, typeChecker, []string{"sequelize-typescript"}) {
			return decorator
		}
	}
	return nil
}

func decoratedTable(declaration *ast.Node, className *ast.Node, decorator *model.DecoratorCall, typeChecker *checker.Checker) *model.SchemaTable {
	table := newTable(className, className.Text())
	applyOptions(table, argumentAt(decorator.Args, 0), className.Text(), typeChecker)
	groups := newIndexGroups()
	for _, member := range declaration.Members() {
		readDecoratedProperty(table, member, groups, typeChecker)
	}
	for _, index := range groups.indexes.Values() {
		table.Indexes = append(table.Indexes, *index)
	}
	return finishTable(table)
}

// readAttributes reads the attribute objects of Model.init and sequelize.define: `{ email: { type, unique: true,
// field: 'e' } }`.
func readAttributes(table *model.SchemaTable, attributes *ast.Node) {
	if attributes == nil || !ast.IsObjectLiteralExpression(attributes) {
		table.Complete = boolPointer(false)
		return
	}
	groups := newIndexGroups()
	for _, property := range attributes.Properties() {
		name, _ := perfanalysis.PropertyName(property)
		if name == "" || !ast.IsPropertyAssignment(property) {
			table.Complete = boolPointer(false)
			continue
		}
		value := callsyntax.SkipOuterExpressions(property.Initializer())
		var options *ast.Node
		if ast.IsObjectLiteralExpression(value) {
			options = value
		}
		var dbName *string
		if field, ok := perfanalysis.StringValue(perfanalysis.ObjectProperty(options, "field")); ok {
			dbName = &field
		}
		typeName, hasTypeName := dataTypeName(value)
		column := addColumn(table, columnSource{name: name, dbName: dbName, typ: columnKind(typeName, hasTypeName), node: property.Name()})
		if hasGetterOption(options) {
			column.Getter = true
		}
		if isTrue(perfanalysis.ObjectProperty(options, "primaryKey")) {
			table.Indexes = append(table.Indexes, schema.CreateIndex(schema.IndexInit{Keys: []model.SchemaIndexKey{{Column: name}}, Unique: true, Primary: true, Line: column.Line}))
		}
		readUniqueOption(table, groups, column, options)
		readReference(column, options)
	}
	for _, index := range groups.indexes.Values() {
		table.Indexes = append(table.Indexes, *index)
	}
}

// readUniqueOption applies the `unique` option of one attribute; an option the scan cannot read leaves the table
// incomplete.
func readUniqueOption(table *model.SchemaTable, groups *indexGroups, column *model.SchemaColumn, options *ast.Node) {
	if options == nil {
		return
	}
	unique, uniqueUnknown := coresyntaxast.EffectiveProperty(options, "unique", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if unique == nil && !uniqueUnknown {
		return
	}
	var option *ast.Node
	if !uniqueUnknown && ast.IsPropertyAssignment(unique) {
		option = callsyntax.SkipOuterExpressions(unique.Initializer())
	}
	if optionText, _ := perfanalysis.StringValue(option); isTrue(option) || optionText != "" {
		addColumnUnique(groups, column, option)
	} else if option == nil || option.Kind != ast.KindFalseKeyword {
		table.Complete = boolPointer(false)
	}
}

// readReference applies the `references` option of one attribute.
func readReference(column *model.SchemaColumn, options *ast.Node) {
	references := perfanalysis.ObjectProperty(options, "references")
	if references == nil {
		return
	}
	referenced := perfanalysis.ObjectProperty(references, "model")
	target, ok := perfanalysis.StringValue(referenced)
	if !ok {
		target = ""
		if referenced != nil && ast.IsIdentifier(referenced) {
			target = referenced.Text()
		}
	}
	referencedKey, hasKey := perfanalysis.StringValue(perfanalysis.ObjectProperty(references, "key"))
	if !hasKey {
		referencedKey = "id"
	}
	column.ForeignKey = &model.ColumnForeignKey{Table: target, Column: referencedKey}
}

func argumentObject(node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	value := callsyntax.SkipOuterExpressions(node)
	if ast.IsObjectLiteralExpression(value) {
		return value
	}
	return nil
}

func directSetupStatement(call *ast.Node) bool {
	statement := tsx.Parent(sharedmisc.OutermostExpression(call))
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	scope := tsx.Parent(statement)
	if ast.IsSourceFile(scope) {
		return true
	}
	if !ast.IsBlock(scope) {
		return false
	}
	setup := tsx.Parent(scope)
	if ast.IsFunctionDeclaration(setup) {
		return ast.IsSourceFile(tsx.Parent(setup))
	}
	if !ast.IsArrowFunction(setup) && !ast.IsFunctionExpression(setup) {
		return false
	}
	variable := tsx.Parent(setup)
	return ast.IsVariableDeclaration(variable) &&
		ast.IsVariableDeclarationList(tsx.Parent(variable)) &&
		ast.IsVariableStatement(tsx.Parent(tsx.Parent(variable))) &&
		ast.IsSourceFile(tsx.Parent(tsx.Parent(tsx.Parent(variable))))
}

// questionDotToken reports whether a property access, element access or call has `?.`.
func questionDotToken(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindPropertyAccessExpression:
		return node.AsPropertyAccessExpression().QuestionDotToken != nil
	case ast.KindElementAccessExpression:
		return node.AsElementAccessExpression().QuestionDotToken != nil
	case ast.KindCallExpression:
		return node.AsCallExpression().QuestionDotToken != nil
	}
	return false
}

// initializedTable: models may register their attributes in an exported setup function. Only accept direct statements
// so a conditional choice of schemas stays unknown.
func initializedTable(declaration *ast.Node, className *ast.Node, typeChecker *checker.Checker) *model.SchemaTable {
	name := className.Text()
	source := ast.GetSourceFileOfNode(declaration)
	var initCall *ast.Node
	// An initializer in a branch cannot establish a schema, but can invalidate a seemingly unconditional initializer
	// on the fall-through path.
	for _, reference := range coresyntaxast.ReferencesOf(className, source.AsNode(), typeChecker) {
		receiver := sharedmisc.OutermostExpression(reference)
		access := tsx.Parent(receiver)
		if (!ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access)) || access.Expression() != receiver {
			continue
		}
		if member, ok := coresyntaxast.StaticMemberName(access); !ok || member != "init" {
			continue
		}
		callee := sharedmisc.OutermostExpression(access)
		call := tsx.Parent(callee)
		if !ast.IsCallExpression(call) || call.Expression() != callee {
			continue
		}
		if initCall != nil || questionDotToken(access) || questionDotToken(call) || !directSetupStatement(call) {
			return nil
		}
		initCall = call
	}
	if initCall == nil {
		return nil
	}
	arguments := tsx.Arguments(initCall)
	options := argumentObject(argumentAt(arguments, 1))
	tableName := name
	if modelName, ok := perfanalysis.StringValue(perfanalysis.ObjectProperty(options, "modelName")); ok {
		tableName = modelName
	}
	table := newTable(className, tableName)
	readAttributes(table, argumentObject(argumentAt(arguments, 0)))
	applyOptions(table, argumentAt(arguments, 1), table.Name, typeChecker)
	return finishTable(table)
}

func definedTable(call *ast.Node, typeChecker *checker.Checker) *model.SchemaTable {
	arguments := tsx.Arguments(call)
	modelName, _ := perfanalysis.StringValue(argumentAt(arguments, 0))
	if modelName == "" {
		return nil
	}
	table := newTable(call, modelName)
	readAttributes(table, argumentObject(argumentAt(arguments, 1)))
	applyOptions(table, argumentAt(arguments, 2), modelName, typeChecker)
	return finishTable(table)
}

func buildTableSequelize(declaration *ast.Node, typeChecker *checker.Checker) *model.SchemaTable {
	if ast.IsClassDeclaration(declaration) && declaration.Name() != nil {
		decorator := tableDecorator(declaration, typeChecker)
		if decorator != nil {
			return decoratedTable(declaration, declaration.Name(), decorator, typeChecker)
		}
		return initializedTable(declaration, declaration.Name(), typeChecker)
	}
	if ast.IsCallExpression(declaration) {
		if name, ok := perfanalysis.CalleeName(declaration); ok && name == "define" &&
			declaredInPackage(declaration.Expression(), typeChecker, sequelizePackages) {
			return definedTable(declaration, typeChecker)
		}
	}
	return nil
}

func tableForDeclaration(declaration *ast.Node, typeChecker *checker.Checker) *model.SchemaTable {
	tables := tablesOf(sequelizeTableCache, typeChecker)
	if _, ok := tables[declaration]; !ok {
		tables[declaration] = buildTableSequelize(declaration, typeChecker)
	}
	return tables[declaration]
}

func SequelizeDefinition(call *ast.Node, checker *checker.Checker) *model.SchemaTable {
	method, _ := perfanalysis.CalleeName(call)
	if method == "define" {
		return tableForDeclaration(call, checker)
	}
	if method == "init" && ast.IsPropertyAccessExpression(call.Expression()) &&
		declaredInPackage(call.Expression(), checker, sequelizePackages) {
		return SequelizeTableOf(call.Expression().Expression(), checker)
	}
	return nil
}

// SequelizeTableOf: `User` in `User.findAll(...)` -> the table its class or `sequelize.define(...)` declares.
func SequelizeTableOf(expression *ast.Node, checker *checker.Checker) *model.SchemaTable {
	var value *ast.Node
	if expression != nil {
		value = callsyntax.SkipOuterExpressions(expression)
	}
	if value == nil || (!ast.IsIdentifier(value) && !ast.IsPropertyAccessExpression(value)) {
		return nil
	}
	declaration := firstClassDeclaration(perfanalysis.ResolvedSymbol(value, checker))
	if declaration == nil {
		declaration = perfanalysis.InitializerOf(value, checker)
	}
	if declaration == nil {
		return nil
	}
	return tableForDeclaration(declaration, checker)
}
