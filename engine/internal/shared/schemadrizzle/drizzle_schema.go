package schemadrizzle

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type tableOrigin struct {
	dialect    string
	schemaName string
}

var tableConstructors = map[string]string{
	"pgTable":          "postgres",
	"mysqlTable":       "mysql",
	"sqliteTable":      "sqlite",
	"singlestoreTable": "mysql",
}
var schemaConstructors = map[string]string{"pgSchema": "postgres", "mysqlSchema": "mysql"}
var indexBuilders = map[string]bool{"index": true, "uniqueIndex": true, "unique": true, "primaryKey": true}

// Extras that never create an index; anything else unknown makes the table's index list incomplete.
var nonIndexExtras = map[string]bool{"check": true, "foreignKey": true, "pgPolicy": true, "policy": true}
var booleanBuilders = map[string]bool{"boolean": true}
var enumBuilders = map[string]bool{"mysqlEnum": true, "pgEnum": true}
var drizzlePackages = []string{"drizzle-orm"}

var tableCache = newSchemaCache("schemadrizzle.drizzle.tableCache")

// tableDialect: `pgTable(...)`, `mysqlTable(...)` or `pgSchema('auth').table(...)` imported from drizzle-orm.
func tableDialect(call *ast.Node, typeChecker *checker.Checker) *tableOrigin {
	callee := call.Expression()
	if ast.IsIdentifier(callee) {
		if dialect, ok := tableConstructors[callee.Text()]; ok {
			if declaredInPackage(callee, typeChecker, drizzlePackages) {
				return &tableOrigin{dialect: dialect}
			}
			return nil
		}
	}
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "table" {
		return nil
	}
	var owner *ast.Node
	if ast.IsCallExpression(callee.Expression()) {
		owner = callee.Expression()
	} else {
		owner = perfanalysis.InitializerOf(callee.Expression(), typeChecker)
	}
	if owner == nil || !ast.IsCallExpression(owner) || !ast.IsIdentifier(owner.Expression()) {
		return nil
	}
	dialect := schemaConstructors[owner.Expression().Text()]
	schemaName, _ := perfanalysis.StringValue(argumentAt(tsx.Arguments(owner), 0))
	if dialect == "" || schemaName == "" || !declaredInPackage(owner.Expression(), typeChecker, drizzlePackages) {
		return nil
	}
	return &tableOrigin{dialect: dialect, schemaName: schemaName}
}

// BuilderChain is the column builder chain, innermost call first: `uuid('id').notNull().primaryKey()`.
func BuilderChain(expression *ast.Node) []*ast.Node {
	calls := []*ast.Node{}
	current := callsyntax.SkipOuterExpressions(expression)
	for ast.IsCallExpression(current) {
		calls = append([]*ast.Node{current}, calls...)
		if !ast.IsPropertyAccessExpression(current.Expression()) {
			break
		}
		current = callsyntax.SkipOuterExpressions(current.Expression().Expression())
	}
	return calls
}

func isEnumBuilderName(name string, ok bool) bool {
	return ok && enumBuilders[name]
}

func isEnumBuilder(call *ast.Node, typeChecker *checker.Checker) bool {
	if name, ok := perfanalysis.CalleeName(call); ok && enumBuilders[name] {
		return true
	}
	var options *ast.Node
	for _, argument := range tsx.Arguments(call) {
		if ast.IsObjectLiteralExpression(argument) {
			options = argument
			break
		}
	}
	if perfanalysis.ObjectProperty(options, "enum") != nil {
		return true
	}
	if !ast.IsIdentifier(call.Expression()) {
		return false
	}
	initializer := perfanalysis.InitializerOf(call.Expression(), typeChecker)
	if initializer == nil || !ast.IsCallExpression(initializer) {
		return false
	}
	return isEnumBuilderName(perfanalysis.CalleeName(initializer))
}

func referenceTarget(call *ast.Node) *model.ColumnForeignKey {
	var callback *ast.Node
	if first := argumentAt(tsx.Arguments(call), 0); first != nil {
		callback = callsyntax.SkipOuterExpressions(first)
	}
	var body *ast.Node
	if callback != nil && ast.IsArrowFunction(callback) {
		body = callsyntax.SkipOuterExpressions(callback.Body())
	}
	if body != nil && ast.IsPropertyAccessExpression(body) {
		return &model.ColumnForeignKey{Table: nodeText(body.Expression()), Column: body.Name().Text()}
	}
	return &model.ColumnForeignKey{Table: "", Column: ""}
}

func readColumn(table *model.SchemaTable, property *ast.Node, typeChecker *checker.Checker, declarations *IndexDeclarations) bool {
	name, ok := perfanalysis.PropertyName(property)
	if !ok || name == "" || !ast.IsPropertyAssignment(property) {
		return false
	}
	replacing := table.Columns.Has(name)
	if declarations != nil && replacing {
		declarations.overridden = true
		return false
	}
	chain := BuilderChain(property.Initializer())
	if len(chain) == 0 {
		return false
	}
	builder, modifiers := chain[0], chain[1:]
	builderName, hasBuilderName := perfanalysis.CalleeName(builder)
	columnType := builderName
	if hasBuilderName && booleanBuilders[builderName] {
		columnType = "boolean"
	} else if isEnumBuilder(builder, typeChecker) {
		columnType = "enum"
	}
	where := perfanalysis.Location(property.Name())
	dbName := name
	if value, ok := perfanalysis.StringValue(argumentAt(tsx.Arguments(builder), 0)); ok {
		dbName = value
	} else if declarations != nil && len(tsx.Arguments(builder)) > 0 && !ast.IsObjectLiteralExpression(tsx.Arguments(builder)[0]) {
		declarations.UncertainNames = true
	}
	column := schema.CreateColumn(schema.ColumnInit{
		Name:   name,
		DbName: dbName,
		Type:   columnType,
		File:   where.File,
		Line:   intPointer(where.Line),
		Column: intPointer(where.Column),
	})
	// An explicit empty column name stays empty in the TypeScript; CreateColumn would default it to the name.
	column.DbName = dbName
	if replacing {
		// Only inline constraints exist before readExtras. A spread override replaces these with the column.
		table.Indexes = slices.DeleteFunc(table.Indexes, func(index model.SchemaIndex) bool {
			return index.Keys[0].Column == name
		})
	}
	table.Columns.Set(name, column)
	for _, modifier := range modifiers {
		method, _ := perfanalysis.CalleeName(modifier)
		if declarations != nil && method == "unique" && len(tsx.Arguments(modifier)) > 0 {
			// A named constraint does not have the conventional name inferred from its column.
			declarations.UncertainNames = true
			if len(tsx.Arguments(modifier)) > 1 {
				continue
			}
		}
		if method == "primaryKey" || method == "unique" {
			primary := method == "primaryKey"
			index := schema.CreateIndex(schema.IndexInit{
				Keys: []model.SchemaIndexKey{{Column: name}}, Unique: true, Primary: primary, Line: intPointer(where.Line),
			})
			index.Constraint = declarations != nil
			table.Indexes = append(table.Indexes, index)
		} else if method == "references" {
			column.ForeignKey = referenceTarget(modifier)
		}
	}
	return true
}

// DrizzleColumnsObject is the object literal of a table's columns argument, written directly or returned by the
// `(t) => ({ ... })` callback form; nil for anything else.
func DrizzleColumnsObject(argument *ast.Node) *ast.Node {
	if argument == nil {
		return nil
	}
	value := callsyntax.SkipOuterExpressions(argument)
	if ast.IsArrowFunction(value) && !ast.IsBlock(value.Body()) {
		value = callsyntax.SkipOuterExpressions(value.Body())
	}
	if !ast.IsObjectLiteralExpression(value) {
		return nil
	}
	return value
}

// A spread of a spread of ... shared columns ends here, which also stops a cycle.
const maxColumnSpreadDepth = 4

// readColumns reads every column, following a spread such as `...timestamps` to its const object literal. An
// unreadable column stops the walk, as its table is then incomplete.
func readColumns(table *model.SchemaTable, columns *ast.Node, typeChecker *checker.Checker, depth int, declarations *IndexDeclarations) bool {
	for _, property := range columns.Properties() {
		if ast.IsSpreadAssignment(property) && depth < maxColumnSpreadDepth {
			spread := perfanalysis.InitializerOf(property.Expression(), typeChecker)
			if spread != nil && ast.IsObjectLiteralExpression(spread) && readColumns(table, spread, typeChecker, depth+1, declarations) {
				continue
			}
			return false
		}
		if !readColumn(table, property, typeChecker, declarations) {
			return false
		}
	}
	return true
}

// columnParameter is the `parameter: string | Map<string, string>` of the extras readers: the table parameter's name,
// or the destructured names mapped to their column keys.
type columnParameter struct {
	name  string
	names map[string]string
	// isName: name is set, names is not.
	isName bool
}

// tableColumnName is the column an expression names ("" when undefined; an empty name is as good as none).
func tableColumnName(expression *ast.Node, parameter columnParameter) string {
	value := callsyntax.SkipOuterExpressions(expression)
	if !parameter.isName {
		if ast.IsIdentifier(value) {
			return parameter.names[value.Text()]
		}
		return ""
	}
	if ast.IsPropertyAccessExpression(value) && ast.IsIdentifier(value.Expression()) && value.Expression().Text() == parameter.name {
		return value.Name().Text()
	}
	return ""
}

func templateText(template *ast.Node, table *model.SchemaTable, parameter columnParameter) (string, bool) {
	if ast.IsNoSubstitutionTemplateLiteral(template) {
		return template.Text(), true
	}
	text := template.AsTemplateExpression().Head.Text()
	for _, span := range template.AsTemplateExpression().TemplateSpans.Nodes {
		column := tableColumnName(span.AsTemplateSpan().Expression, parameter)
		if column == "" {
			return "", false
		}
		if declared, ok := table.Columns.Get(column); ok {
			text += declared.DbName
		} else {
			text += column
		}
		text += span.AsTemplateSpan().Literal.Text()
	}
	return text, true
}

// indexKey: `t.a`, `t.a.desc()`, `t.a.op('gin_trgm_ops')` or `sql\`lower(${t.a})\“.
func indexKey(expression *ast.Node, table *model.SchemaTable, parameter columnParameter) *model.SchemaIndexKey {
	value := callsyntax.SkipOuterExpressions(expression)
	key := model.SchemaIndexKey{}
	for ast.IsCallExpression(value) && ast.IsPropertyAccessExpression(value.Expression()) {
		modifier := value.Expression().Name().Text()
		if modifier == "op" {
			key.Opclass, _ = perfanalysis.StringValue(argumentAt(tsx.Arguments(value), 0))
		} else if modifier == "desc" {
			key.Direction = "desc"
		} else if modifier != "asc" && modifier != "nullsFirst" && modifier != "nullsLast" {
			return nil
		}
		value = callsyntax.SkipOuterExpressions(value.Expression().Expression())
	}
	if ast.IsTaggedTemplateExpression(value) && ast.IsIdentifier(value.AsTaggedTemplateExpression().Tag) &&
		value.AsTaggedTemplateExpression().Tag.Text() == "sql" {
		text, ok := templateText(value.AsTaggedTemplateExpression().Template, table, parameter)
		if !ok {
			return nil
		}
		key.Expression = text
		return &key
	}
	column := tableColumnName(value, parameter)
	if column == "" {
		return nil
	}
	key.Column = column
	return &key
}

func primaryKeyColumns(call *ast.Node) []*ast.Node {
	arguments := tsx.Arguments(call)
	var config *ast.Node
	if first := argumentAt(arguments, 0); first != nil {
		config = callsyntax.SkipOuterExpressions(first)
	}
	var columns *ast.Node
	if config != nil && ast.IsObjectLiteralExpression(config) {
		columns = perfanalysis.ObjectProperty(config, "columns")
	}
	if columns != nil && ast.IsArrayLiteralExpression(columns) {
		return append([]*ast.Node{}, columns.Elements()...)
	}
	return append([]*ast.Node{}, arguments...)
}

// importedName: `index as mysqlIndex` is still drizzle's index(); the declared name decides.
func importedName(call *ast.Node, typeChecker *checker.Checker) (string, bool) {
	if !ast.IsIdentifier(call.Expression()) {
		return "", false
	}
	symbol := perfanalysis.ResolvedSymbol(call.Expression(), typeChecker)
	if symbol != nil && declaredInPackage(call.Expression(), typeChecker, drizzlePackages) {
		return symbol.Name, true
	}
	return "", false
}

// readExtra reads one extras entry, e.g. `index('n').using('gin', t.a).where(sql\`...\`)`; false when it cannot be
// read.
func readExtra(table *model.SchemaTable, expression *ast.Node, parameter columnParameter, typeChecker *checker.Checker, declarations *IndexDeclarations) bool {
	chain := BuilderChain(expression)
	if len(chain) == 0 {
		return false
	}
	builder, steps := chain[0], chain[1:]
	kind, hasKind := importedName(builder, typeChecker)
	if declarations != nil && declarations.Unresolved {
		kind = unresolvedBuilder(builder.Expression(), table.Dialect, typeChecker)
		hasKind = kind != ""
	}
	if hasKind && nonIndexExtras[kind] {
		return true
	}
	if !hasKind || !indexBuilders[kind] {
		return false
	}
	keyExpressions := []*ast.Node{}
	if kind == "primaryKey" {
		keyExpressions = primaryKeyColumns(builder)
	}
	method := "btree"
	var predicate *string
	for _, step := range steps {
		name, hasName := perfanalysis.CalleeName(step)
		stepArguments := tsx.Arguments(step)
		if hasName && (name == "on" || name == "onOnly") {
			keyExpressions = append([]*ast.Node{}, stepArguments...)
		} else if hasName && name == "using" {
			method = ""
			if value, ok := perfanalysis.StringValue(argumentAt(stepArguments, 0)); ok {
				method = jskit.ToLowerCase(value)
			}
			if len(stepArguments) > 1 {
				keyExpressions = append([]*ast.Node{}, stepArguments[1:]...)
			}
		} else if hasName && name == "where" {
			text := ""
			if first := argumentAt(stepArguments, 0); first != nil {
				text = nodeText(first)
			}
			predicate = &text
		} else if !hasName || (name != "concurrently" && name != "nullsNotDistinct" && name != "with") {
			return false
		}
	}
	keys := make([]model.SchemaIndexKey, 0, len(keyExpressions))
	allDefined := true
	for _, keyExpression := range keyExpressions {
		key := indexKey(keyExpression, table, parameter)
		if key == nil {
			allDefined = false
			continue
		}
		keys = append(keys, *key)
	}
	if method == "" || len(keyExpressions) == 0 || !allDefined {
		return false
	}
	var name *string
	if value, ok := perfanalysis.StringValue(argumentAt(tsx.Arguments(builder), 0)); ok {
		name = &value
	}
	line := intPointer(perfanalysis.Location(builder).Line)
	if declarations != nil {
		if declarations.Builders == nil {
			declarations.Builders = map[*int]*ast.Node{}
		}
		declarations.Builders[line] = builder
		if ast.IsPropertyAssignment(expression.Parent) && perfanalysis.Location(expression.Parent).Line == *line {
			declarations.Builders[line] = expression.Parent
		}
	}
	index := schema.CreateIndex(schema.IndexInit{
		Name:      optionalText(name),
		Keys:      keys,
		Unique:    kind != "index",
		Primary:   kind == "primaryKey",
		Method:    method,
		Predicate: optionalText(predicate),
		Line:      line,
	})
	index.Constraint = declarations != nil && kind == "unique"
	table.Indexes = append(table.Indexes, index)
	return true
}

// extrasEntries is the entries of the extras callback's returned array or object; false when undefined.
func extrasEntries(callback *ast.Node) ([]*ast.Node, bool) {
	body := callsyntax.SkipOuterExpressions(callback.Body())
	if ast.IsBlock(body) {
		statements := tsx.Statements(body)
		var statement *ast.Node
		if len(statements) == 1 {
			statement = statements[0]
		}
		if statement == nil || !ast.IsReturnStatement(statement) || statement.Expression() == nil {
			return nil, false
		}
		body = callsyntax.SkipOuterExpressions(statement.Expression())
	}
	if ast.IsArrayLiteralExpression(body) {
		return append([]*ast.Node{}, body.Elements()...), true
	}
	if ast.IsObjectLiteralExpression(body) {
		properties := body.Properties()
		assignments := []*ast.Node{}
		for _, property := range properties {
			if ast.IsPropertyAssignment(property) {
				assignments = append(assignments, property.Initializer())
			}
		}
		if len(assignments) != len(properties) {
			return nil, false
		}
		return assignments, true
	}
	return nil, false
}

// readExtras: an unreadable extras entry might be an index, so rules treat the table as having unknown indexes.
func readExtras(table *model.SchemaTable, argument *ast.Node, typeChecker *checker.Checker, declarations *IndexDeclarations) bool {
	var callback *ast.Node
	if argument != nil {
		callback = callsyntax.SkipOuterExpressions(argument)
	}
	if callback == nil {
		return true
	}
	if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return false
	}
	parameters := tsx.Parameters(callback)
	if len(parameters) == 0 {
		return true
	}
	parameter := parameters[0].Name()
	names := map[string]string{}
	if ast.IsObjectBindingPattern(parameter) {
		for _, element := range parameter.Elements() {
			key := element.PropertyName()
			if key == nil {
				key = element.Name()
			}
			bindingElement := element.AsBindingElement()
			if bindingElement.DotDotDotToken != nil || bindingElement.Initializer != nil || !ast.IsIdentifier(element.Name()) ||
				!(ast.IsIdentifier(key) || ast.IsStringLiteral(key)) {
				return false
			}
			names[element.Name().Text()] = key.Text()
		}
	} else if !ast.IsIdentifier(parameter) {
		return false
	}
	entries, ok := extrasEntries(callback)
	if !ok {
		return false
	}
	columnReader := columnParameter{names: names}
	if ast.IsIdentifier(parameter) {
		columnReader = columnParameter{name: parameter.Text(), isName: true}
	}
	for _, entry := range entries {
		if declarations != nil && unmodelledIndexOptions(entry) {
			continue
		}
		if !readExtra(table, entry, columnReader, typeChecker, declarations) {
			return false
		}
	}
	return true
}

func buildTableDrizzle(call *ast.Node, dialect string, schemaName string, typeChecker *checker.Checker, declarations *IndexDeclarations) *model.SchemaTable {
	arguments := tsx.Arguments(call)
	name, _ := perfanalysis.StringValue(argumentAt(arguments, 0))
	columns := DrizzleColumnsObject(argumentAt(arguments, 1))
	if name == "" || columns == nil {
		return nil
	}
	where := perfanalysis.Location(call)
	dbName := name
	if schemaName != "" {
		dbName = schemaName + "." + name
	}
	table := schema.CreateTable(schema.TableInit{
		Name:    name,
		DbName:  dbName,
		Dialect: dialect,
		File:    where.File,
		Line:    intPointer(where.Line),
		Column:  intPointer(where.Column),
	})
	table.Orm = model.SchemaOrmDrizzle
	complete := readColumns(table, columns, typeChecker, 0, declarations)
	complete = readExtras(table, argumentAt(arguments, 2), typeChecker, declarations) && complete
	table.Complete = &complete
	for index := range table.Indexes {
		table.Indexes[index].File = where.File
	}
	return table
}

// DrizzleTableFromCall returns the table a `pgTable(...)` call declares, or nil for any other call.
func DrizzleTableFromCall(call *ast.Node, checker *checker.Checker) *model.SchemaTable {
	tables := tablesOf(tableCache, checker)
	if table, ok := tables[call]; ok {
		return table
	}
	var table *model.SchemaTable
	if ast.IsCallExpression(call) {
		if origin := tableDialect(call, checker); origin != nil {
			table = buildTableDrizzle(call, origin.dialect, origin.schemaName, checker, nil)
		}
	}
	tables[call] = table
	return table
}

// DrizzleTable: `orders` or `schema.orders` -> the table its declaration builds.
func DrizzleTable(expression *ast.Node, checker *checker.Checker) *model.SchemaTable {
	value := callsyntax.SkipOuterExpressions(expression)
	if !ast.IsIdentifier(value) && !ast.IsPropertyAccessExpression(value) {
		return nil
	}
	initializer := perfanalysis.InitializerOf(value, checker)
	if initializer != nil && ast.IsCallExpression(initializer) {
		return DrizzleTableFromCall(initializer, checker)
	}
	return nil
}

// DrizzleColumn: `orders.customerId` -> { table, column: 'customerId' } when the column is declared in that table.
func DrizzleColumn(expression *ast.Node, checker *checker.Checker) *model.ColumnReference {
	value := callsyntax.SkipOuterExpressions(expression)
	if !ast.IsPropertyAccessExpression(value) {
		return nil
	}
	table := DrizzleTable(value.Expression(), checker)
	if table != nil && table.Columns.Has(value.Name().Text()) {
		return &model.ColumnReference{Table: table, Column: value.Name().Text()}
	}
	return nil
}
