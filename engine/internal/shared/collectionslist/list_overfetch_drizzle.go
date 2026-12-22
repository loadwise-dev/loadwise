// Port of lib/performance/collections/list-overfetch-drizzle.ts.
// Drizzle list reads with no projection, `db.select().from(table)` and `db.query.<table>.findMany()`
// without `columns`, against a table whose definition has large columns.
package collectionslist

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestsequelize"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schemadrizzle"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// tableShape is the large columns of one table definition, and the columns that identify a single row.
type tableShape struct {
	definition *ast.Node
	wide       []model.SchemaColumn
	unique     map[string]bool
}

var drizzlePackages = []string{"drizzle-orm"}
var tableDialects = map[string]string{
	"pgTable":     "pg",
	"mysqlTable":  "mysql",
	"sqliteTable": "sqlite",
}

// Postgres `text` is the everyday string type and SQLite stores every string as text, so there only
// explicitly large builders count; in MySQL `text` is chosen over `varchar` on purpose.
var wideBuilders = map[string]map[string]bool{
	"pg":     jskit.SetOf("json", "jsonb", "bytea"),
	"mysql":  jskit.SetOf("json", "text", "mediumtext", "longtext", "blob", "mediumblob", "longblob"),
	"sqlite": jskit.SetOf("blob"),
}
var wideCustomTypes = jskit.SetOf(
	"json",
	"jsonb",
	"bytea",
	"blob",
	"mediumblob",
	"longblob",
	"mediumtext",
	"longtext",
)
var selectMethods = jskit.SetOf("select", "selectDistinct")

// Steps after `.from(table)` that keep the query a plain list read; joins, grouping, subqueries and
// single-row terminals make it something else.
var listSteps = jskit.SetOf("where", "orderBy", "limit", "offset", "$dynamic", "prepare", "execute", "all")
var uniqueModifiers = jskit.SetOf("primaryKey", "unique")

const selectFix = "Pass `select()` a field map with only the fields the list needs"
const relationalFix = "Add `columns` with only the fields the list needs"

func returnedString(body *ast.Node) (string, bool) {
	if body == nil {
		return "", false
	}
	if !ast.IsBlock(body) {
		return perfanalysis.StringValue(body)
	}
	statements := tsx.Statements(body)
	if len(statements) == 1 && ast.IsReturnStatement(statements[0]) {
		return perfanalysis.StringValue(statements[0].Expression())
	}
	return "", false
}

// customDataType: `const bytea = customType<{ data: Buffer }>({ dataType() { return 'bytea'; } })`.
func customDataType(callee *ast.Node, typeChecker *checker.Checker) (string, bool) {
	definition := perfanalysis.InitializerOf(callee, typeChecker)
	if definition == nil || !ast.IsCallExpression(definition) {
		return "", false
	}
	if name, ok := perfanalysis.CalleeName(definition); !ok || name != "customType" {
		return "", false
	}
	if !declaredInPackage(tsx.Unreparse(definition.Expression()), typeChecker, drizzlePackages) {
		return "", false
	}
	arguments := tsx.Arguments(definition)
	if len(arguments) == 0 {
		return "", false
	}
	options := skipOuterExpressions(arguments[0])
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return "", false
	}
	var member *ast.Node
	for _, property := range options.Properties() {
		if name, ok := perfanalysis.PropertyName(property); ok && name == "dataType" {
			member = property
			break
		}
	}
	if member != nil && ast.IsMethodDeclaration(member) {
		return returnedString(member.Body())
	}
	var value *ast.Node
	if member != nil && ast.IsPropertyAssignment(member) {
		value = skipOuterExpressions(tsx.Unreparse(member.Initializer()))
	}
	if value != nil && (ast.IsArrowFunction(value) || ast.IsFunctionExpression(value)) {
		return returnedString(value.Body())
	}
	return "", false
}

func builderOption(builder *ast.Node, name string) *ast.Node {
	for _, argument := range tsx.Arguments(builder) {
		if ast.IsObjectLiteralExpression(skipOuterExpressions(argument)) {
			return perfanalysis.ObjectProperty(skipOuterExpressions(argument), name)
		}
	}
	return nil
}

// wideBuilderType is the large type a column builder declares, or ("", false) for an ordinary or unreadable one.
func wideBuilderType(builder *ast.Node, dialect string, typeChecker *checker.Checker) (string, bool) {
	callee := tsx.Unreparse(builder.Expression())
	if !ast.IsIdentifier(callee) {
		return "", false
	}
	if !declaredInPackage(callee, typeChecker, drizzlePackages) {
		dataType, ok := customDataType(callee, typeChecker)
		dataType = jskit.ToLowerCase(dataType)
		if ok && dataType != "" && wideCustomTypes[dataType] {
			return dataType, true
		}
		return "", false
	}
	symbol := perfanalysis.ResolvedSymbol(callee, typeChecker)
	if symbol == nil || symbol.Name == "" || builderOption(builder, "enum") != nil {
		return "", false
	}
	name := symbol.Name
	mode, _ := perfanalysis.StringValue(builderOption(builder, "mode"))
	// SQLite keeps JSON in a text column; a bigint blob is eight bytes.
	if dialect == "sqlite" && name == "text" {
		if mode == "json" {
			return "text json", true
		}
		return "", false
	}
	if dialect == "sqlite" && name == "blob" && mode == "bigint" {
		return "", false
	}
	if wideBuilders[dialect][name] {
		return name, true
	}
	return "", false
}

func tableDialect(definition *ast.Node, typeChecker *checker.Checker) (string, bool) {
	callee := tsx.Unreparse(definition.Expression())
	if !ast.IsIdentifier(callee) || !declaredInPackage(callee, typeChecker, drizzlePackages) {
		return "", false
	}
	symbol := perfanalysis.ResolvedSymbol(callee, typeChecker)
	if symbol == nil || symbol.Name == "" {
		return "", false
	}
	dialect, ok := tableDialects[symbol.Name]
	return dialect, ok
}

func shapeOf(definition *ast.Node, typeChecker *checker.Checker) *tableShape {
	dialect, hasDialect := tableDialect(definition, typeChecker)
	arguments := tsx.Arguments(definition)
	var columns *ast.Node
	if len(arguments) > 1 {
		columns = skipOuterExpressions(arguments[1])
	}
	if !hasDialect || columns == nil || !ast.IsObjectLiteralExpression(columns) {
		return nil
	}
	shape := &tableShape{definition: definition, wide: []model.SchemaColumn{}, unique: map[string]bool{}}
	for _, property := range columns.Properties() {
		name, ok := perfanalysis.PropertyName(property)
		if !ok || name == "" || !ast.IsPropertyAssignment(property) {
			continue
		}
		chain := schemadrizzle.BuilderChain(tsx.Unreparse(property.Initializer()))
		if len(chain) == 0 {
			continue
		}
		builder, modifiers := chain[0], chain[1:]
		if columnType, ok := wideBuilderType(builder, dialect, typeChecker); ok && columnType != "" {
			shape.wide = append(shape.wide, wideColumn(name, columnType))
		}
		for _, modifier := range modifiers {
			if modifierName, _ := perfanalysis.CalleeName(modifier); uniqueModifiers[modifierName] {
				shape.unique[name] = true
				break
			}
		}
	}
	return shape
}

// tableShapeOf: `posts` or `schema.posts` -> the shape of the `pgTable(...)` it names.
func tableShapeOf(expression *ast.Node, typeChecker *checker.Checker) *tableShape {
	value := skipOuterExpressions(expression)
	if value == nil || (!ast.IsIdentifier(value) && !ast.IsPropertyAccessExpression(value)) {
		return nil
	}
	definition := perfanalysis.InitializerOf(value, typeChecker)
	if definition != nil && ast.IsCallExpression(definition) {
		return shapeOf(definition, typeChecker)
	}
	return nil
}

func isDrizzleFunction(call *ast.Node, name string, typeChecker *checker.Checker) bool {
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsIdentifier(callee) || !declaredInPackage(callee, typeChecker, drizzlePackages) {
		return false
	}
	symbol := perfanalysis.ResolvedSymbol(callee, typeChecker)
	return symbol != nil && symbol.Name == name
}

// firstArgument is `call.arguments[0]` through skipOuterExpressions; nil when there is none.
func firstArgument(call *ast.Node) *ast.Node {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	return skipOuterExpressions(arguments[0])
}

// matchesOneRow: `eq(posts.id, id)`, alone or inside `and(...)`, on a primary key or unique column picks one row.
func matchesOneRow(condition *ast.Node, shape *tableShape, typeChecker *checker.Checker) bool {
	value := skipOuterExpressions(condition)
	if value == nil || !ast.IsCallExpression(value) {
		return false
	}
	if isDrizzleFunction(value, "and", typeChecker) {
		for _, argument := range tsx.Arguments(value) {
			if matchesOneRow(argument, shape, typeChecker) {
				return true
			}
		}
		return false
	}
	column := firstArgument(value)
	return isDrizzleFunction(value, "eq", typeChecker) &&
		column != nil &&
		ast.IsPropertyAccessExpression(column) &&
		shape.unique[column.Name().Text()] &&
		perfanalysis.InitializerOf(tsx.Unreparse(column.Expression()), typeChecker) == shape.definition
}

// callbackMatchesOneRow: `(posts, { eq }) => eq(posts.id, id)`, alone or inside `and(...)`: the relational query's
// callback form, whose table and operators are parameters.
func callbackMatchesOneRow(condition *ast.Node, table string, shape *tableShape) bool {
	value := skipOuterExpressions(condition)
	if !ast.IsCallExpression(value) || !ast.IsIdentifier(tsx.Unreparse(value.Expression())) {
		return false
	}
	calleeName := tsx.Unreparse(value.Expression()).Text()
	if calleeName == "and" {
		for _, argument := range tsx.Arguments(value) {
			if callbackMatchesOneRow(argument, table, shape) {
				return true
			}
		}
		return false
	}
	column := firstArgument(value)
	return calleeName == "eq" &&
		column != nil &&
		ast.IsPropertyAccessExpression(column) &&
		ast.IsIdentifier(tsx.Unreparse(column.Expression())) &&
		tsx.Unreparse(column.Expression()).Text() == table &&
		shape.unique[column.Name().Text()]
}

// whereMatchesOneRow: the relational `where`: a filter expression, or a callback that returns one.
func whereMatchesOneRow(where *ast.Node, shape *tableShape, typeChecker *checker.Checker) bool {
	value := skipOuterExpressions(where)
	if value == nil || (!ast.IsArrowFunction(value) && !ast.IsFunctionExpression(value)) {
		return matchesOneRow(value, shape, typeChecker)
	}
	parameters := tsx.Parameters(value)
	if len(parameters) == 0 || !ast.IsIdentifier(parameters[0].Name()) {
		return false
	}
	table := parameters[0].Name()
	body := value.Body()
	if body != nil && ast.IsBlock(body) {
		statements := tsx.Statements(body)
		body = nil
		if len(statements) == 1 && ast.IsReturnStatement(statements[0]) {
			body = statements[0].Expression()
		}
	}
	return body != nil && ast.IsExpression(body) && callbackMatchesOneRow(body, table.Text(), shape)
}

// listChain: the `.where(...).orderBy(...).limit(...)` steps after `.from(table)` and the call that ends the
// chain; ok is false when the chain does something other than read a list.
func listChain(from *ast.Node) (steps map[string]*ast.Node, query *ast.Node, ok bool) {
	steps = map[string]*ast.Node{}
	query = from
	for {
		access := tsx.Parent(query)
		if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != query {
			break
		}
		call := tsx.Parent(access)
		if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != access {
			return nil, nil, false
		}
		name := access.Name().Text()
		if _, seen := steps[name]; !listSteps[name] || seen {
			return nil, nil, false
		}
		steps[name] = call
		query = call
	}
	return steps, query, true
}

func selectAll(call *ast.Node, access *ast.Node, typeChecker *checker.Checker) *WideList {
	arguments := tsx.Arguments(call)
	if access.Name().Text() != "from" || len(arguments) != 1 {
		return nil
	}
	selectCall := skipOuterExpressions(tsx.Unreparse(access.Expression()))
	if !ast.IsCallExpression(selectCall) || len(tsx.Arguments(selectCall)) != 0 {
		return nil
	}
	if name, _ := perfanalysis.CalleeName(selectCall); !selectMethods[name] {
		return nil
	}
	if !declaredInPackage(access, typeChecker, drizzlePackages) {
		return nil
	}
	shape := tableShapeOf(arguments[0], typeChecker)
	if shape == nil || len(shape.wide) == 0 {
		return nil
	}
	steps, query, ok := listChain(call)
	if !ok || readsOneRow(query) {
		return nil
	}
	if limit := steps["limit"]; limit != nil {
		limitArguments := tsx.Arguments(limit)
		if len(limitArguments) == 0 || isQuietLimit(limitArguments[0]) {
			return nil
		}
	}
	var condition *ast.Node
	if where := steps["where"]; where != nil && len(tsx.Arguments(where)) > 0 {
		condition = tsx.Arguments(where)[0]
	}
	if matchesOneRow(condition, shape, typeChecker) {
		return nil
	}
	return &WideList{Query: query, Node: access.Name(), Label: "select()", Columns: shape.wide, Fix: selectFix}
}

// databaseSchema: `drizzle(client, { schema })` or `db: NodePgDatabase<typeof schema>` -> `schema`.
func databaseSchema(database *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := skipOuterExpressions(database)
	symbol := perfanalysis.ResolvedSymbol(value, typeChecker)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if typed := perfanalysis.DeclaredTypeOf(declaration); typed != nil {
		if !ast.IsTypeReferenceNode(typed) || len(typed.TypeArguments()) == 0 {
			return nil
		}
		schemaType := typed.TypeArguments()[0]
		if ast.IsTypeQueryNode(schemaType) && ast.IsIdentifier(schemaType.AsTypeQueryNode().ExprName) {
			return schemaType.AsTypeQueryNode().ExprName
		}
		return nil
	}
	initializer := perfanalysis.DeclarationInitializer(declaration)
	created := skipOuterExpressions(initializer)
	if created == nil || !ast.IsCallExpression(created) || !declaredInPackage(tsx.Unreparse(created.Expression()), typeChecker, drizzlePackages) {
		return nil
	}
	for _, argument := range tsx.Arguments(created) {
		options := skipOuterExpressions(argument)
		if !ast.IsObjectLiteralExpression(options) {
			continue
		}
		if schema := optionValue(options, "schema"); schema != nil {
			return schema
		}
	}
	return nil
}

// memberTable: a schema member, such as an exported `posts` or a `{ posts: postsTable }` entry, -> its table.
func memberTable(member *ast.Symbol, typeChecker *checker.Checker) *tableShape {
	symbol := member
	if member.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(member)
	}
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if ast.IsShorthandPropertyAssignment(declaration) {
		valueSymbol := typeChecker.GetShorthandAssignmentValueSymbol(declaration)
		if valueSymbol == nil || valueSymbol.ValueDeclaration == nil {
			return nil
		}
		target := valueSymbol.ValueDeclaration
		if ast.IsVariableDeclaration(target) && ast.IsIdentifier(target.Name()) {
			return tableShapeOf(target.Name(), typeChecker)
		}
		return nil
	}
	if ast.IsPropertyAssignment(declaration) {
		return tableShapeOf(tsx.Unreparse(declaration.Initializer()), typeChecker)
	}
	if ast.IsVariableDeclaration(declaration) && ast.IsIdentifier(declaration.Name()) {
		return tableShapeOf(declaration.Name(), typeChecker)
	}
	return nil
}

// relationalTable: `db.query.posts` -> the `posts` table of the schema `db` was created with.
func relationalTable(access *ast.Node, typeChecker *checker.Checker) *tableShape {
	tableAccess := skipOuterExpressions(tsx.Unreparse(access.Expression()))
	if !ast.IsPropertyAccessExpression(tableAccess) {
		return nil
	}
	queryAccess := skipOuterExpressions(tsx.Unreparse(tableAccess.Expression()))
	if !ast.IsPropertyAccessExpression(queryAccess) || queryAccess.Name().Text() != "query" {
		return nil
	}
	schema := databaseSchema(tsx.Unreparse(queryAccess.Expression()), typeChecker)
	if schema == nil {
		return nil
	}
	member := typeChecker.GetPropertyOfType(typeChecker.GetTypeAtLocation(schema), tableAccess.Name().Text())
	if member == nil {
		return nil
	}
	return memberTable(member, typeChecker)
}

func relationalFindMany(call *ast.Node, access *ast.Node, typeChecker *checker.Checker) *WideList {
	if !requestsequelize.IsDrizzleRelationalList(access.Name(), typeChecker) {
		return nil
	}
	options := firstArgument(call)
	if options != nil && !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	if options != nil {
		// A spread may carry `columns`; a shorthand `limit` is not a literal.
		for _, property := range options.Properties() {
			if ast.IsSpreadAssignment(property) {
				return nil
			}
		}
		if optionValue(options, "columns") != nil || isQuietLimit(optionValue(options, "limit")) {
			return nil
		}
	}
	shape := relationalTable(access, typeChecker)
	if shape == nil || len(shape.wide) == 0 || readsOneRow(call) {
		return nil
	}
	if options != nil && whereMatchesOneRow(optionValue(options, "where"), shape, typeChecker) {
		return nil
	}
	return &WideList{Query: call, Node: access.Name(), Label: "findMany()", Columns: shape.wide, Fix: relationalFix}
}

// DrizzleWideList returns nil when the call is not a wide Drizzle list read.
func DrizzleWideList(call *ast.Node, access *ast.Node, checker *checker.Checker) *WideList {
	if list := selectAll(call, access, checker); list != nil {
		return list
	}
	return relationalFindMany(call, access, checker)
}
