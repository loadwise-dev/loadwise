package schemadrizzle

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type joinColumnInput struct {
	name       string
	where      model.FileLocation
	relation   *model.DecoratorCall
	joinColumn *model.DecoratorCall
}

var typeormPackages = []string{"typeorm"}
var primaryDecorators = map[string]bool{"PrimaryColumn": true, "PrimaryGeneratedColumn": true, "ObjectIdColumn": true}
var columnDecorators = map[string]bool{
	"Column":                 true,
	"CreateDateColumn":       true,
	"UpdateDateColumn":       true,
	"DeleteDateColumn":       true,
	"VersionColumn":          true,
	"PrimaryColumn":          true,
	"PrimaryGeneratedColumn": true,
	"ObjectIdColumn":         true,
}
var relationDecorators = map[string]bool{"ManyToOne": true, "OneToOne": true}

// Each step up the class hierarchy is one declaration lookup; real entity bases are one or two levels deep.
const maxInheritanceDepth = 5

// typeormTableCache and typeormRowCache are tableCache and rowCache of this file.
var typeormTableCache = newSchemaCache("schemadrizzle.typeorm.tableCache")
var typeormRowCache = newSchemaCache("schemadrizzle.typeorm.rowCache")

func typeormDecorators(node *ast.Node, typeChecker *checker.Checker) []*model.DecoratorCall {
	decorators := []*model.DecoratorCall{}
	for _, decoratorNode := range perfanalysis.DecoratorsOf(node) {
		decorator := perfanalysis.DecoratorCall(decoratorNode)
		if decorator != nil && declaredInPackage(decorator.Callee, typeChecker, typeormPackages) {
			decorators = append(decorators, decorator)
		}
	}
	return decorators
}

// Patterns of typeormSnakeCase (distinct from the one of text-helpers.ts); the classes are spelled out, so Go's
// regexp agrees with the JavaScript one.
var typeormSnakeLowerUpper = regexp.MustCompile(`([a-z0-9])([A-Z])`)
var typeormSnakeUpperRun = regexp.MustCompile(`([A-Z])([A-Z][a-z])`)

func typeormSnakeCase(name string) string {
	name = typeormSnakeLowerUpper.ReplaceAllString(name, "${1}_${2}")
	name = typeormSnakeUpperRun.ReplaceAllString(name, "${1}_${2}")
	return jskit.ToLowerCase(name)
}

// stringList is the strings of an array literal; false when undefined.
func stringList(node *ast.Node) ([]string, bool) {
	if node == nil {
		return nil, false
	}
	value := callsyntax.SkipOuterExpressions(node)
	if !ast.IsArrayLiteralExpression(value) {
		return nil, false
	}
	items := []string{}
	for _, element := range value.Elements() {
		item, ok := perfanalysis.StringValue(element)
		if !ok {
			return nil, false
		}
		items = append(items, item)
	}
	return items, true
}

// propertyList: `(entity) => [entity.a, entity.b]` names the same properties as `['a', 'b']`; false when undefined.
func propertyList(node *ast.Node) ([]string, bool) {
	if node == nil {
		return nil, false
	}
	value := callsyntax.SkipOuterExpressions(node)
	if !ast.IsArrowFunction(value) {
		return stringList(value)
	}
	body := callsyntax.SkipOuterExpressions(value.Body())
	if !ast.IsArrayLiteralExpression(body) {
		return nil, false
	}
	names := []string{}
	for _, element := range body.Elements() {
		item := callsyntax.SkipOuterExpressions(element)
		if !ast.IsPropertyAccessExpression(item) {
			return nil, false
		}
		names = append(names, item.Name().Text())
	}
	return names, true
}

func optionsArgument(arguments []*ast.Node) *ast.Node {
	for _, argument := range arguments {
		node := callsyntax.SkipOuterExpressions(argument)
		if ast.IsObjectLiteralExpression(node) {
			return node
		}
	}
	return nil
}

func hasDynamicProperties(options *ast.Node) bool {
	if options == nil {
		return false
	}
	for _, property := range options.Properties() {
		if ast.IsSpreadAssignment(property) || (property.Name() != nil && ast.IsComputedPropertyName(property.Name())) {
			return true
		}
	}
	return false
}

// unreadableBoolean: only a literal boolean proves a flag; a computed one may be false at runtime.
func unreadableBoolean(options *ast.Node, names []string) bool {
	for _, name := range names {
		value := perfanalysis.ObjectProperty(options, name)
		if value != nil && value.Kind != ast.KindTrueKeyword && value.Kind != ast.KindFalseKeyword {
			return true
		}
	}
	return false
}

// syncedIndex: `synchronize: false` keeps the index out of schema synchronisation, so the database may not hold the
// constraint this declaration describes.
func syncedIndex(options *ast.Node) bool {
	synchronize := perfanalysis.ObjectProperty(options, "synchronize")
	return synchronize == nil || synchronize.Kind == ast.KindTrueKeyword
}

func booleanOption(options *ast.Node, name string) bool {
	value := perfanalysis.ObjectProperty(options, name)
	return value != nil && value.Kind == ast.KindTrueKeyword
}

// indexMethod is nil where TypeScript returns undefined.
func indexMethod(options *ast.Node) *string {
	if booleanOption(options, "spatial") {
		return stringPointer("spatial")
	}
	if booleanOption(options, "fulltext") {
		return stringPointer("fulltext")
	}
	return nil
}

// wherePredicate: any `where` makes the index partial. A template with substitutions has no static text, so its
// source stands in.
func wherePredicate(options *ast.Node) *string {
	where := perfanalysis.ObjectProperty(options, "where")
	if where == nil {
		return nil
	}
	if text, ok := perfanalysis.StringValue(where); ok {
		return &text
	}
	return stringPointer(nodeText(where))
}

// withSource: `source` names the decorator or option that declares the index, since one column can carry several.
func withSource(index model.SchemaIndex, source string, constraint bool) model.SchemaIndex {
	index.Source = source
	if constraint {
		index.Constraint = true
	}
	return index
}

// classIndex: `@Index(['a', 'b'], { unique, where })`, `@Index('name', ['a'])` or `@Unique('name', ['a'])`; false when
// undefined.
func classIndex(decorator *model.DecoratorCall, line int) (model.SchemaIndex, bool) {
	first := argumentAt(decorator.Args, 0)
	second := argumentAt(decorator.Args, 1)
	name, hasName := perfanalysis.StringValue(first)
	var columns []string
	var hasColumns bool
	if !hasName {
		columns, hasColumns = propertyList(first)
	} else {
		columns, hasColumns = propertyList(second)
	}
	if !hasColumns || len(columns) == 0 {
		return model.SchemaIndex{}, false
	}
	options := optionsArgument(decorator.Args)
	var optionsArg *ast.Node
	if !hasName {
		optionsArg = argumentAt(decorator.Args, 1)
	} else {
		optionsArg = argumentAt(decorator.Args, 2)
	}
	if decorator.Name == "Index" &&
		(hasDynamicProperties(options) ||
			unreadableBoolean(options, []string{"unique", "spatial", "fulltext"}) ||
			(optionsArg != nil && !ast.IsObjectLiteralExpression(callsyntax.SkipOuterExpressions(optionsArg)))) {
		return model.SchemaIndex{}, false
	}
	isUnique := decorator.Name == "Unique" || booleanOption(options, "unique")
	keys := make([]model.SchemaIndexKey, 0, len(columns))
	for _, column := range columns {
		keys = append(keys, model.SchemaIndexKey{Column: column})
	}
	var indexName *string
	if hasName {
		indexName = &name
	}
	var predicate *string
	if decorator.Name == "Index" {
		predicate = wherePredicate(options)
	}
	index := schema.CreateIndex(schema.IndexInit{
		Name:      optionalText(indexName),
		Keys:      keys,
		Unique:    isUnique,
		Method:    optionalText(indexMethod(options)),
		Predicate: optionalText(predicate),
		Line:      intPointer(line),
	})
	if decorator.Name == "Index" && !syncedIndex(options) {
		index.Unenforced = true
	}
	return withSource(index, "@"+decorator.Name, decorator.Name == "Unique"), true
}

// columnOptions is the options object and the type name ("" when undefined) of a column decorator.
func columnOptions(decorator *model.DecoratorCall) (options *ast.Node, typeName string) {
	options = optionsArgument(decorator.Args)
	typeName, ok := perfanalysis.StringValue(argumentAt(decorator.Args, 0))
	if !ok {
		typeName, _ = perfanalysis.StringValue(perfanalysis.ObjectProperty(options, "type"))
	}
	return options, typeName
}

func columnType(typeName string, options *ast.Node, property *ast.Node) string {
	if typeName == "boolean" || typeName == "bool" || perfanalysis.ObjectProperty(options, "enum") != nil {
		if typeName == "boolean" || typeName == "bool" {
			return "boolean"
		}
		return "enum"
	}
	if typeName != "" {
		return typeName
	}
	if declared := tsx.DeclaredType(property); declared != nil && declared.Kind == ast.KindBooleanKeyword {
		return "boolean"
	}
	return "unknown"
}

func findDecorator(decorators []*model.DecoratorCall, accepts func(decorator *model.DecoratorCall) bool) *model.DecoratorCall {
	for _, decorator := range decorators {
		if accepts(decorator) {
			return decorator
		}
	}
	return nil
}

func readProperty(table *model.SchemaTable, property *ast.Node, typeChecker *checker.Checker) {
	if !ast.IsPropertyDeclaration(property) || property.Name() == nil || !ast.IsIdentifier(property.Name()) {
		return
	}
	decorators := typeormDecorators(property, typeChecker)
	name := property.Name().Text()
	where := perfanalysis.Location(property.Name())
	columnDecorator := findDecorator(decorators, func(decorator *model.DecoratorCall) bool { return columnDecorators[decorator.Name] })
	relation := findDecorator(decorators, func(decorator *model.DecoratorCall) bool { return relationDecorators[decorator.Name] })
	joinColumn := findDecorator(decorators, func(decorator *model.DecoratorCall) bool { return decorator.Name == "JoinColumn" })
	if columnDecorator != nil {
		options, typeName := columnOptions(columnDecorator)
		dynamicOptions := hasDynamicProperties(options) || unreadableBoolean(options, []string{"primary", "unique"})
		if dynamicOptions {
			table.Complete = boolPointer(false)
		}
		dbName := name
		if value, ok := perfanalysis.StringValue(perfanalysis.ObjectProperty(options, "name")); ok {
			dbName = value
		}
		column := schema.CreateColumn(schema.ColumnInit{
			Name:   name,
			DbName: dbName,
			Type:   columnType(typeName, options, property),
			File:   where.File,
			Line:   intPointer(where.Line),
			Column: intPointer(where.Column),
		})
		// An explicit empty column name stays empty in the TypeScript; CreateColumn would default it to the name.
		column.DbName = dbName
		// The type of an array column names its element, so `text` with `array: true` is a list of short strings.
		if booleanOption(options, "array") {
			column.Array = true
		}
		table.Columns.Set(name, column)
		primary := primaryDecorators[columnDecorator.Name] || (!dynamicOptions && booleanOption(options, "primary"))
		if primary {
			table.Indexes = append(table.Indexes, schema.CreateIndex(schema.IndexInit{
				Keys: []model.SchemaIndexKey{{Column: name}}, Unique: true, Primary: primary, Line: intPointer(where.Line),
			}))
		}
		if !dynamicOptions && booleanOption(options, "unique") {
			index := schema.CreateIndex(schema.IndexInit{Keys: []model.SchemaIndexKey{{Column: name}}, Unique: true, Line: intPointer(where.Line)})
			table.Indexes = append(table.Indexes, withSource(index, "unique: true", true))
		}
	} else if relation != nil && (joinColumn != nil || relation.Name == "ManyToOne") {
		readJoinColumn(table, joinColumnInput{name: name, where: where, relation: relation, joinColumn: joinColumn})
	}
	for _, decorator := range decorators {
		if decorator.Name != "Index" {
			continue
		}
		options := optionsArgument(decorator.Args)
		var optionsArg *ast.Node
		for _, argument := range decorator.Args {
			if _, ok := perfanalysis.StringValue(argument); !ok {
				optionsArg = argument
				break
			}
		}
		if hasDynamicProperties(options) ||
			unreadableBoolean(options, []string{"unique", "spatial", "fulltext"}) ||
			(optionsArg != nil && !ast.IsObjectLiteralExpression(callsyntax.SkipOuterExpressions(optionsArg))) {
			table.Complete = boolPointer(false)
			continue
		}
		indexedColumn := name
		if relation != nil {
			indexedColumn = relationColumn(table, name)
		}
		var indexName *string
		if value, ok := perfanalysis.StringValue(argumentAt(decorator.Args, 0)); ok {
			indexName = &value
		}
		index := schema.CreateIndex(schema.IndexInit{
			Name:      optionalText(indexName),
			Keys:      []model.SchemaIndexKey{{Column: indexedColumn}},
			Unique:    booleanOption(options, "unique"),
			Method:    optionalText(indexMethod(options)),
			Predicate: optionalText(wherePredicate(options)),
			Line:      intPointer(where.Line),
		})
		if !syncedIndex(options) {
			index.Unenforced = true
		}
		table.Indexes = append(table.Indexes, withSource(index, "@Index", false))
	}
}

// relationColumn is the foreign key column of a relation property, or the property name where none was read.
func relationColumn(table *model.SchemaTable, property string) string {
	for _, field := range table.Columns.Values() {
		if field.ForeignKey != nil && field.ForeignKey.Property == property {
			return field.Name
		}
	}
	return property
}

// singleJoinColumn is the object parameter of readSingleJoinColumn; a nil propertyName is the missing key.
type singleJoinColumn struct {
	name         string
	where        model.FileLocation
	targetName   string
	options      *ast.Node
	propertyName *string
}

// readSingleJoinColumn: the owning side of a relation: its database column is the explicit @JoinColumn name. False
// when undefined.
func readSingleJoinColumn(table *model.SchemaTable, input singleJoinColumn) (string, bool) {
	dbName, hasDbName := perfanalysis.StringValue(perfanalysis.ObjectProperty(input.options, "name"))
	if input.propertyName == nil && !hasDbName {
		return "", false
	}
	resolvedDbName := input.name + "Id"
	if hasDbName {
		resolvedDbName = dbName
	}
	referencedColumn := "id"
	if value, ok := perfanalysis.StringValue(perfanalysis.ObjectProperty(input.options, "referencedColumnName")); ok {
		referencedColumn = value
	}
	foreignKey := &model.ColumnForeignKey{Table: input.targetName, Column: referencedColumn, ExplicitName: hasDbName}
	if input.propertyName != nil {
		foreignKey.Property = *input.propertyName
	}
	var existing *model.SchemaColumn
	for _, column := range table.Columns.Values() {
		if column.DbName == resolvedDbName {
			existing = column
			break
		}
	}
	if existing != nil {
		existing.ForeignKey = foreignKey
	} else {
		columnName := resolvedDbName
		if input.propertyName != nil {
			columnName = *input.propertyName
		}
		column := schema.CreateColumn(schema.ColumnInit{
			Name:       columnName,
			DbName:     resolvedDbName,
			Type:       "relation",
			File:       input.where.File,
			Line:       intPointer(input.where.Line),
			Column:     intPointer(input.where.Column),
			ForeignKey: foreignKey,
		})
		// An explicit empty @JoinColumn name stays empty in the TypeScript; CreateColumn would default it to the name.
		column.DbName = resolvedDbName
		table.Columns.Set(column.Name, column)
	}
	return resolvedDbName, true
}

func readJoinColumn(table *model.SchemaTable, input joinColumnInput) {
	name, where, relation, joinColumn := input.name, input.where, input.relation, input.joinColumn
	var target *ast.Node
	if first := argumentAt(relation.Args, 0); first != nil {
		target = callsyntax.SkipOuterExpressions(first)
	}
	var targetBody *ast.Node
	if target != nil && ast.IsArrowFunction(target) {
		targetBody = callsyntax.SkipOuterExpressions(target.Body())
	}
	targetName := ""
	if targetBody != nil && ast.IsIdentifier(targetBody) {
		targetName = targetBody.Text()
	}
	var firstArg *ast.Node
	if joinColumn != nil {
		if first := argumentAt(joinColumn.Args, 0); first != nil {
			firstArg = callsyntax.SkipOuterExpressions(first)
		}
	}
	if firstArg != nil && ast.IsArrayLiteralExpression(firstArg) {
		optionObjects := []*ast.Node{}
		for _, element := range firstArg.Elements() {
			item := callsyntax.SkipOuterExpressions(element)
			if ast.IsObjectLiteralExpression(item) && !hasDynamicProperties(item) {
				optionObjects = append(optionObjects, item)
			}
		}
		if len(optionObjects) == 0 || len(optionObjects) != len(firstArg.Elements()) {
			table.Complete = boolPointer(false)
			return
		}
		if len(optionObjects) == 1 {
			dbName, ok := readSingleJoinColumn(table, singleJoinColumn{
				name: name, where: where, targetName: targetName, options: optionObjects[0], propertyName: &name,
			})
			if ok && dbName != "" && relation.Name == "OneToOne" {
				table.Indexes = append(table.Indexes, schema.CreateIndex(schema.IndexInit{
					Keys: []model.SchemaIndexKey{{Column: dbName}}, Unique: true, Line: intPointer(where.Line),
				}))
			}
			return
		}
		keys := []model.SchemaIndexKey{}
		allDefined := true
		for _, options := range optionObjects {
			dbName, ok := readSingleJoinColumn(table, singleJoinColumn{name: name, where: where, targetName: targetName, options: options})
			if !ok {
				allDefined = false
				continue
			}
			keys = append(keys, model.SchemaIndexKey{Column: dbName})
		}
		if !allDefined {
			table.Complete = boolPointer(false)
			return
		}
		if relation.Name == "OneToOne" {
			table.Indexes = append(table.Indexes, schema.CreateIndex(schema.IndexInit{Keys: keys, Unique: true, Line: intPointer(where.Line)}))
		}
		return
	}
	if firstArg != nil && (!ast.IsObjectLiteralExpression(firstArg) || hasDynamicProperties(firstArg)) {
		table.Complete = boolPointer(false)
		return
	}
	var options *ast.Node
	if firstArg != nil && ast.IsObjectLiteralExpression(firstArg) {
		options = firstArg
	}
	dbName, ok := readSingleJoinColumn(table, singleJoinColumn{
		name: name, where: where, targetName: targetName, options: options, propertyName: &name,
	})
	// TypeORM backs the owning side of a one-to-one with a unique constraint.
	if ok && dbName != "" && relation.Name == "OneToOne" {
		table.Indexes = append(table.Indexes, schema.CreateIndex(schema.IndexInit{
			Keys: []model.SchemaIndexKey{{Column: dbName}}, Unique: true, Line: intPointer(where.Line),
		}))
	}
}

// extendsExpression is the expression of the first `extends` type; nil when undefined.
func extendsExpression(declaration *ast.Node) *ast.Node {
	clauses := declaration.ClassLikeData().HeritageClauses
	if clauses == nil {
		return nil
	}
	for _, heritage := range clauses.Nodes {
		if heritage.AsHeritageClause().Token != ast.KindExtendsKeyword {
			continue
		}
		types := heritage.AsHeritageClause().Types
		if types == nil || len(types.Nodes) == 0 {
			return nil
		}
		return types.Nodes[0].Expression()
	}
	return nil
}

func firstClassDeclaration(symbol *ast.Symbol) *ast.Node {
	if symbol == nil {
		return nil
	}
	for _, declaration := range symbol.Declarations {
		if ast.IsClassDeclaration(declaration) {
			return declaration
		}
	}
	return nil
}

func baseClass(declaration *ast.Node, typeChecker *checker.Checker) *ast.Node {
	expression := extendsExpression(declaration)
	if expression == nil {
		return nil
	}
	base := firstClassDeclaration(perfanalysis.ResolvedSymbol(expression, typeChecker))
	if base != nil && !declaredInPackage(expression, typeChecker, typeormPackages) {
		return base
	}
	return nil
}

// classChain lists the class and its bases, parents first, so the entity's own declarations replace inherited ones of
// the same name. A base this reader cannot resolve may declare keys, so the answers drawn from the chain stay open.
func classChain(declaration *ast.Node, typeChecker *checker.Checker) (chain []*ast.Node, complete bool) {
	chain = []*ast.Node{declaration}
	for depth := 0; depth < maxInheritanceDepth; depth++ {
		parent := extendsExpression(chain[0])
		if parent == nil {
			return chain, true
		}
		base := baseClass(chain[0], typeChecker)
		// TypeORM's own base classes declare no entity columns; any other unreadable base may.
		if base == nil {
			return chain, declaredInPackage(parent, typeChecker, typeormPackages)
		}
		chain = append([]*ast.Node{base}, chain...)
	}
	return chain, extendsExpression(chain[0]) == nil
}

func entityDecorator(declaration *ast.Node, typeChecker *checker.Checker) *model.DecoratorCall {
	return findDecorator(typeormDecorators(declaration, typeChecker), func(decorator *model.DecoratorCall) bool {
		return decorator.Name == "Entity" || decorator.Name == "ViewEntity" || decorator.Name == "ChildEntity"
	})
}

func buildTableTypeorm(declaration *ast.Node, typeChecker *checker.Checker, allowChildEntity bool) *model.SchemaTable {
	entity := entityDecorator(declaration, typeChecker)
	allowed := entity != nil && (entity.Name == "Entity" || (allowChildEntity && entity.Name == "ChildEntity"))
	if entity == nil || !allowed || declaration.Name() == nil {
		return nil
	}
	options := optionsArgument(entity.Args)
	tableName, hasTableName := perfanalysis.StringValue(argumentAt(entity.Args, 0))
	if !hasTableName {
		tableName, hasTableName = perfanalysis.StringValue(perfanalysis.ObjectProperty(options, "name"))
	}
	schemaName, _ := perfanalysis.StringValue(perfanalysis.ObjectProperty(options, "schema"))
	baseName := tableName
	if !hasTableName {
		baseName = typeormSnakeCase(declaration.Name().Text())
	}
	where := perfanalysis.Location(declaration.Name())
	dbName := baseName
	if schemaName != "" {
		dbName = schemaName + "." + baseName
	}
	table := schema.CreateTable(schema.TableInit{
		Name:   declaration.Name().Text(),
		DbName: dbName,
		File:   where.File,
		Line:   intPointer(where.Line),
		Column: intPointer(where.Column),
	})
	// An explicit empty table name stays empty in the TypeScript; CreateTable would default it to the class name.
	table.DbName = dbName
	table.Orm = model.SchemaOrmTypeorm
	chain, complete := classChain(declaration, typeChecker)
	hasRootEntity := entity.Name == "Entity"
	if !hasRootEntity {
		for _, owner := range chain {
			if owner == declaration {
				continue
			}
			if ownerEntity := entityDecorator(owner, typeChecker); ownerEntity != nil && ownerEntity.Name == "Entity" {
				hasRootEntity = true
				break
			}
		}
	}
	table.Complete = boolPointer(complete && hasRootEntity)
	for _, owner := range chain {
		locationNode := owner.Name()
		if locationNode == nil {
			locationNode = owner
		}
		ownerLocation := perfanalysis.Location(locationNode)
		firstOwnIndex := len(table.Indexes)
		for _, member := range owner.Members() {
			readProperty(table, member, typeChecker)
		}
		for _, decorator := range typeormDecorators(owner, typeChecker) {
			if decorator.Name != "Index" && decorator.Name != "Unique" {
				continue
			}
			if index, ok := classIndex(decorator, ownerLocation.Line); ok {
				table.Indexes = append(table.Indexes, index)
			} else {
				table.Complete = boolPointer(false)
			}
		}
		// An inherited index keeps the base class's file, so its line is read in the file that declares it.
		for index := firstOwnIndex; index < len(table.Indexes); index++ {
			table.Indexes[index].File = ownerLocation.File
		}
	}
	schema.MergePrimaryKeys(table)
	for index := range table.Indexes {
		if table.Indexes[index].File == "" {
			table.Indexes[index].File = where.File
		}
	}
	return table
}

// TypeormTable is the table an `@Entity()` class declares; nil for any other class, views included.
func TypeormTable(declaration *ast.Node, checker *checker.Checker) *model.SchemaTable {
	if declaration == nil || !ast.IsClassDeclaration(declaration) {
		return nil
	}
	tables := tablesOf(typeormTableCache, checker)
	if _, ok := tables[declaration]; !ok {
		tables[declaration] = buildTableTypeorm(declaration, checker, false)
	}
	return tables[declaration]
}

// TypeormRowTable is the table an `@Entity()` or `@ChildEntity()` class reads from.
func TypeormRowTable(declaration *ast.Node, checker *checker.Checker) *model.SchemaTable {
	if declaration == nil || !ast.IsClassDeclaration(declaration) {
		return nil
	}
	entity := entityDecorator(declaration, checker)
	if entity != nil && entity.Name == "Entity" {
		return TypeormTable(declaration, checker)
	}
	rowTables := tablesOf(typeormRowCache, checker)
	if _, ok := rowTables[declaration]; !ok {
		rowTables[declaration] = buildTableTypeorm(declaration, checker, true)
	}
	return rowTables[declaration]
}

func HasTypeormEntityDecorator(declaration *ast.Node, checker *checker.Checker) bool {
	return declaration != nil && ast.IsClassDeclaration(declaration) && entityDecorator(declaration, checker) != nil
}

// TypeormTableOf: `User` (an identifier naming an entity class) -> its table.
func TypeormTableOf(expression *ast.Node, checker *checker.Checker) *model.SchemaTable {
	var value *ast.Node
	if expression != nil {
		value = callsyntax.SkipOuterExpressions(expression)
	}
	if value == nil || (!ast.IsIdentifier(value) && !ast.IsPropertyAccessExpression(value)) {
		return nil
	}
	declaration := firstClassDeclaration(perfanalysis.ResolvedSymbol(value, checker))
	return TypeormTable(declaration, checker)
}
