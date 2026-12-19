// Port of lib/performance/orm/row-materialization.ts.
package ormcartesian2

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormprisma"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormtypeorm"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/ormresolverslibrary"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/ormresolverssql"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/queryloopsquery"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/schemadrizzle"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

func init() {
	rule.Register(rule.Entry{
		Hook:  perf.HookCall,
		Name:  "orm/row-materialization#checkRowReads",
		Unit:  "R-perf-orm-cartesian-2",
		Rules: []string{"orm-filter-materialization", "orm-first-materialization", "orm-top-k-materialization", "orm-count-materialization"},
		Node:  checkRowReadsAfterExistence,
	})
}

func firstAdvice(library model.RowLibrary) string {
	switch library {
	case "TypeORM":
		return "Keep `find()` and add `take: 1` to the existing options. Keep reading the first array element. SQL Server requires an order when using `take`."
	case "Sequelize":
		return "Use `findOne()` with the existing where, order, attributes and include options. Keep `raw: true` if the original query sets it. It adds LIMIT 1 and returns null for an empty result."
	case "Mongoose":
		return "Use `findOne()` with the same filter, sort, projection and population. Keep query modifiers such as `lean()`. The query returns null for an empty result."
	case "MikroORM":
		return "Set `limit: 1` on the existing `find()` or `findAll()` options, keeping the filter, orderBy, fields and populate."
	case "MongoDB":
		return "Use `findOne()` with the same filter, sort and projection. It reads one document and returns null for an empty result."
	case "Knex":
		return "Use `.first()`, which adds LIMIT 1 and keeps undefined for an empty result."
	case "Kysely":
		return "Add `.limit(1)` and use `executeTakeFirst()`; `executeTakeFirst()` alone adds no LIMIT."
	case "Drizzle":
		return "Add `.limit(1)`, and keep a deterministic `orderBy` when the chosen row matters."
	case "Objection":
		return "Add `.limit(1)` and use `.first()`; Objection's `first()` adds no LIMIT unless the model sets `useLimitInFirst`."
	case "better-sqlite3":
		return "Use `.get()`, which steps to the first row only and returns undefined when nothing matches."
	}
	return ""
}

// `findBy` takes no order, so its one-row form keeps the filter only.
const typeormFindByAdvice = "Use `findOneBy(where)`, which adds LIMIT 1; it returns null, not undefined, when nothing matches."

func countAdvice(library model.RowLibrary) string {
	switch library {
	case "Drizzle":
		return "Use `db.$count(table, where)` or `select({ total: count() })` with the same filter"
	case "MikroORM":
		return "Use `count()` on the same EntityManager or repository with the same filter"
	case "Objection":
		return "Use `.resultSize()` on the same query"
	case "MongoDB":
		return "Use `collection.countDocuments(filter)` with the same filter"
	}
	return ""
}

func filterAdvice(library model.RowLibrary, field string, hasExistingFilter, hasOrFilter bool) string {
	switch library {
	case "TypeORM":
		return "add `" + field + ": value` to every OR alternative when `where` is an array, and combine it with `And()` wherever the filter already constrains that field"
	case "Sequelize":
		return "`where: { [Op.and]: [where, { " + field + ": value }] }`"
	case "Drizzle":
		return "`and(where, eq(table." + field + ", value))`"
	case "Kysely":
		return "`.where('" + field + "', '=', value)`"
	case "Knex", "Objection":
		if hasOrFilter {
			return "group the existing `orWhere` branches before chaining `.where('" + field + "', value)`"
		}
		return "`.where('" + field + "', value)`"
	default:
		// A read with no filter has nothing to combine, so the direct document is the valid rewrite.
		if hasExistingFilter {
			return "`{ $and: [filter, { " + field + ": value }] }`"
		}
		return "`{ " + field + ": value }`"
	}
}

func topKAdvice(library model.RowLibrary, field string, ascending bool) string {
	upper, lower, order := "DESC", "desc", "-1"
	if ascending {
		upper, lower, order = "ASC", "asc", "1"
	}
	switch library {
	case "TypeORM":
		return "`order: { " + field + ": '" + upper + "' }, take: limit`"
	case "Sequelize":
		return "`order: [['" + field + "', '" + upper + "']], limit`"
	case "MikroORM":
		return "`orderBy: { " + field + ": '" + lower + "' }, limit`"
	case "Mongoose", "MongoDB":
		return "`.sort({ " + field + ": " + order + " }).limit(limit)`"
	case "Drizzle":
		return "`.orderBy(" + lower + "(table." + field + ")).limit(limit)`"
	default:
		return "`.orderBy('" + field + "', '" + lower + "').limit(limit)`"
	}
}

// `const [row] = await query`: one binding, no rest element.
func DestructuredFirst(result *ast.Node) *ast.Node {
	value := sharedmisc.OutermostExpression(result)
	declaration := tsx.Parent(value)
	if !ast.IsVariableDeclaration(declaration) || tsx.Unreparse(declaration.Initializer()) != value {
		return nil
	}
	pattern := declaration.Name()
	if !ast.IsArrayBindingPattern(pattern) || len(pattern.Elements()) != 1 {
		return nil
	}
	element := pattern.Elements()[0]
	if ast.IsBindingElement(element) && element.Name() != nil && element.AsBindingElement().DotDotDotToken == nil {
		return element
	}
	return nil
}

func rowType(result *ast.Node, typeChecker *checker.Checker) *checker.Type {
	typ := typeChecker.GetTypeAtLocation(result)
	if typeChecker.IsArrayType(typ) {
		if arguments := typeChecker.GetTypeArguments(typ); len(arguments) > 0 {
			return arguments[0]
		}
	}
	return nil
}

func decoratorInfo(modifier *ast.Node) (name string, call *ast.Node) {
	if !ast.IsDecorator(modifier) {
		return "", nil
	}
	callee := tsx.Unreparse(modifier.Expression())
	if ast.IsCallExpression(callee) {
		call = callee
		callee = tsx.Unreparse(call.Expression())
	}
	if !ast.IsIdentifier(callee) {
		return "", nil
	}
	return callee.Text(), call
}

func rowDecoratorArgument(call *ast.Node, kind ast.Kind) *ast.Node {
	if call != nil {
		for _, argument := range tsx.Arguments(call) {
			if value := tsx.Unreparse(argument); value.Kind == kind {
				return value
			}
		}
	}
	return nil
}

func hasColumnOption(call *ast.Node, option string) bool {
	options := rowDecoratorArgument(call, ast.KindObjectLiteralExpression)
	if options == nil {
		return false
	}
	for _, property := range options.Properties() {
		if ast.IsPropertyAssignment(property) && ast.IsIdentifier(property.Name()) && property.Name().Text() == option && tsx.Unreparse(property.Initializer()).Kind == ast.KindTrueKeyword {
			return true
		}
	}
	return false
}

func classUniqueColumns(decoratorCall *ast.Node) []string {
	array := rowDecoratorArgument(decoratorCall, ast.KindArrayLiteralExpression)
	if array == nil || len(array.Elements()) == 0 {
		return nil
	}
	columns := make([]string, 0, len(array.Elements()))
	for _, element := range array.Elements() {
		value := tsx.Unreparse(element)
		if !ast.IsStringLiteralLike(value) {
			return nil
		}
		columns = append(columns, value.Text())
	}
	return columns
}

func rowModifiers(node *ast.Node) []*ast.Node {
	if modifiers := node.Modifiers(); modifiers != nil {
		return tsx.WithoutReparsed(modifiers.Nodes)
	}
	return nil
}

func collectClassUniqueSets(entity *ast.Node, uniqueSets *[][]string) {
	for _, modifier := range rowModifiers(entity) {
		name, call := decoratorInfo(modifier)
		if name != "Unique" {
			continue
		}
		if columns := classUniqueColumns(call); columns != nil {
			*uniqueSets = append(*uniqueSets, columns)
		}
	}
}

func collectMemberKeys(member *ast.Node, primaryKeys *[]string, uniqueSets *[][]string, nonUniqueColumns *jskit.Set[string]) {
	if !ast.IsIdentifier(member.Name()) {
		return
	}
	name := member.Name().Text()
	isPrimary, isUnique, isColumn := false, false, false
	for _, modifier := range rowModifiers(member) {
		decorator, call := decoratorInfo(modifier)
		switch decorator {
		case "PrimaryGeneratedColumn", "PrimaryColumn", "ObjectIdColumn", "PrimaryKey", "SerializedPrimaryKey":
			isPrimary = true
		case "Unique":
			isUnique = true
		case "Column", "Property":
			isColumn = true
			isPrimary = isPrimary || hasColumnOption(call, "primary")
			isUnique = isUnique || hasColumnOption(call, "unique")
		}
	}
	if isPrimary {
		*primaryKeys = append(*primaryKeys, name)
	}
	if isUnique {
		*uniqueSets = append(*uniqueSets, []string{name})
	} else if isColumn && !isPrimary {
		nonUniqueColumns.Add(name)
	}
}

func baseEntityClass(entity *ast.Node, typeChecker *checker.Checker) *ast.Node {
	base := ast.GetExtendsHeritageClauseElement(entity)
	if base == nil || !ast.IsIdentifier(tsx.Unreparse(base.Expression())) {
		return nil
	}
	if symbol := typeChecker.GetTypeAtLocation(base).Symbol(); symbol != nil {
		return symbol.ValueDeclaration
	}
	return nil
}

func modelUniqueKeys(row *checker.Type, typeChecker *checker.Checker) ormresolverslibrary.ModelUniqueKeys {
	uniqueSets := [][]string{}
	primaryKeys := []string{}
	nonUniqueColumns := jskit.NewSet[string]()
	visited := map[*ast.Node]bool{}
	var entity *ast.Node
	if row != nil && row.Symbol() != nil {
		entity = row.Symbol().ValueDeclaration
	}
	for entity != nil && ast.IsClassDeclaration(entity) && !visited[entity] {
		visited[entity] = true
		collectClassUniqueSets(entity, &uniqueSets)
		for _, member := range entity.Members() {
			if ast.IsPropertyDeclaration(member) {
				collectMemberKeys(member, &primaryKeys, &uniqueSets, nonUniqueColumns)
			}
		}
		entity = baseEntityClass(entity, typeChecker)
	}
	if len(primaryKeys) > 0 {
		uniqueSets = append(uniqueSets, primaryKeys)
	}
	if len(primaryKeys) > 1 {
		for _, key := range primaryKeys {
			unique := false
			for _, set := range uniqueSets {
				if len(set) == 1 && set[0] == key {
					unique = true
					break
				}
			}
			if !unique {
				nonUniqueColumns.Add(key)
			}
		}
	}
	return ormresolverslibrary.ModelUniqueKeys{UniqueSets: uniqueSets, NonUniqueColumns: nonUniqueColumns}
}

// `db.select().from(posts).where(...)`: the table a Drizzle chain reads.
func drizzleFromTable(call *ast.Node) *ast.Node {
	for current := call; ast.IsCallExpression(current); {
		access := tsx.Unreparse(current.Expression())
		if !ast.IsPropertyAccessExpression(access) {
			return nil
		}
		if access.Name().Text() == "from" {
			if arguments := tsx.Arguments(current); len(arguments) > 0 {
				return tsx.Unreparse(arguments[0])
			}
			return nil
		}
		current = ast.SkipOuterExpressions(access.Expression(), ast.OEKAll)
	}
	return nil
}

// Drizzle tables, Sequelize models and Mongoose schemas declare their keys outside any decorated
// class, so their schema readers supply the table.
func schemaTableOf(source model.RowSource, call *ast.Node, typeChecker *checker.Checker) *model.SchemaTable {
	if source.Library == "Drizzle" {
		if table := drizzleFromTable(call); table != nil {
			return schemadrizzle.DrizzleTable(table, typeChecker)
		}
		return nil
	}
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) {
		return nil
	}
	receiver := tsx.Unreparse(access.Expression())
	switch source.Library {
	case "Sequelize":
		return schemadrizzle.SequelizeTableOf(receiver, typeChecker)
	case "Mongoose":
		return schemadrizzle.MongooseTableOf(receiver, typeChecker)
	}
	return nil
}

// The unique keys the schema declares, by property name. A partial or expression index does not make
// every row unique, and a join repeats the row of a unique key.
func withSchemaKeys(keys ormresolverslibrary.ModelUniqueKeys, source model.RowSource, table *model.SchemaTable) ormresolverslibrary.ModelUniqueKeys {
	if table == nil || source.Joined {
		return keys
	}
	columns := table.Columns.Values()
	propertyOf := func(column string) string {
		for _, candidate := range columns {
			if candidate.Name == column || candidate.DbName == column {
				return candidate.Name
			}
		}
		return column
	}
	uniqueSets := append([][]string{}, keys.UniqueSets...)
	for _, index := range table.Indexes {
		if (!index.Unique && !index.Primary) || index.Predicate != "" || len(index.Keys) == 0 {
			continue
		}
		names := make([]string, 0, len(index.Keys))
		for _, key := range index.Keys {
			if key.Column == "" {
				break
			}
			names = append(names, propertyOf(key.Column))
		}
		if len(names) == len(index.Keys) {
			uniqueSets = append(uniqueSets, names)
		}
	}
	return ormresolverslibrary.ModelUniqueKeys{UniqueSets: uniqueSets, NonUniqueColumns: keys.NonUniqueColumns}
}

// TypeORM: the schema reader knows which columns a composite @JoinColumn or a partial index covers,
// so the keys an entity declares decide. A term it cannot see leaves the answer open.
func pinsTypeormFilters(table *model.SchemaTable, filters []model.FilterTerm, typeChecker *checker.Checker) *bool {
	inconclusive := false
	for _, term := range filters {
		var alternatives []*ast.Node
		switch term.Kind {
		case "object":
			alternatives = []*ast.Node{term.Node}
		case "opaque":
			alternatives = term.ReadableAlternatives
		}
		if len(alternatives) == 0 {
			// A `where` this reader cannot see may pin the key.
			inconclusive = true
			continue
		}
		if len(alternatives) > 1 {
			// An OR over two keys can name two rows, so it does not pin one.
			for _, node := range alternatives {
				if ormresolverslibrary.PinsTypeormKey(*table, node, typeChecker) == nil {
					inconclusive = true
					break
				}
			}
			continue
		}
		pinned := ormresolverslibrary.PinsTypeormKey(*table, alternatives[0], typeChecker)
		if pinned == nil {
			inconclusive = true
		} else if *pinned {
			return pinned
		}
	}
	// A declaration the reader could not follow may hide the key that makes this a one-row read.
	if inconclusive || table.Complete == nil || !*table.Complete {
		return nil
	}
	return new(false)
}

func pinsTypeormRowKey(source model.RowSource, row *checker.Type, typeChecker *checker.Checker) *bool {
	var entity *ast.Node
	if row != nil && row.Symbol() != nil {
		for _, declaration := range row.Symbol().Declarations {
			if ast.IsClassDeclaration(declaration) {
				entity = declaration
				break
			}
		}
	}
	if table := schemadrizzle.TypeormRowTable(entity, typeChecker); table != nil {
		return pinsTypeormFilters(table, source.Filters, typeChecker)
	}
	if schemadrizzle.HasTypeormEntityDecorator(entity, typeChecker) {
		return nil
	}
	return ormresolverslibrary.PinsUniqueKey(source, modelUniqueKeys(row, typeChecker), typeChecker)
}

func hasMikroOrmDecorator(entity *ast.Node) bool {
	hasDecorator := func(node *ast.Node) bool {
		for _, modifier := range rowModifiers(node) {
			name, _ := decoratorInfo(modifier)
			switch name {
			case "Entity", "PrimaryKey", "SerializedPrimaryKey", "Property":
				return true
			}
		}
		return false
	}
	if hasDecorator(entity) {
		return true
	}
	for _, member := range entity.Members() {
		if ast.IsPropertyDeclaration(member) && hasDecorator(member) {
			return true
		}
	}
	return false
}

func mikroOrmReadableColumn(row *checker.Type, field string, typeChecker *checker.Checker) *bool {
	if row.Symbol() == nil {
		return nil
	}
	entity := row.Symbol().ValueDeclaration
	if entity == nil || !ast.IsClassDeclaration(entity) || ast.GetSourceFileOfNode(entity).IsDeclarationFile || !hasMikroOrmDecorator(entity) {
		return nil
	}
	symbol := typeChecker.GetPropertyOfType(row, field)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return new(false)
	}
	for _, declaration := range symbol.Declarations {
		if !ast.IsPropertyDeclaration(declaration) {
			continue
		}
		for _, modifier := range rowModifiers(declaration) {
			name, call := decoratorInfo(modifier)
			if name == "PrimaryKey" || name == "SerializedPrimaryKey" {
				return new(true)
			}
			if name != "Property" {
				continue
			}
			options := rowDecoratorArgument(call, ast.KindObjectLiteralExpression)
			if options == nil {
				return new(true)
			}
			for _, property := range options.Properties() {
				if (!ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property)) || !ast.IsIdentifier(property.Name()) || property.Name().Text() != "persist" {
					continue
				}
				// A wrapped literal such as `persist: false as const` is the same option value, and a value
				// that is not a literal true does not prove that the column is stored.
				return new(ast.IsPropertyAssignment(property) && ast.SkipOuterExpressions(property.Initializer(), ast.OEKAll).Kind == ast.KindTrueKeyword)
			}
			return new(true)
		}
	}
	return new(false)
}

func hasSequelizeRawTrue(call *ast.Node) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return false
	}
	argument := ast.SkipOuterExpressions(arguments[0], ast.OEKAll)
	if !ast.IsObjectLiteralExpression(argument) {
		return false
	}
	for _, property := range argument.Properties() {
		if ast.IsPropertyAssignment(property) && ast.IsIdentifier(property.Name()) && property.Name().Text() == "raw" && ast.SkipOuterExpressions(property.Initializer(), ast.OEKAll).Kind == ast.KindTrueKeyword {
			return true
		}
	}
	return false
}

func sequelizeReadableColumn(call *ast.Node, field string, typeChecker *checker.Checker) *bool {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) {
		return nil
	}
	table := schemadrizzle.SequelizeTableOf(tsx.Unreparse(access.Expression()), typeChecker)
	if table == nil {
		return nil
	}
	column, _ := table.Columns.Get(field)
	if column != nil && (column.Type == "virtual" || column.Getter && !hasSequelizeRawTrue(call)) {
		return new(false)
	}
	return new(column != nil)
}

func anyMayBeArray(typ *checker.Type, typeChecker *checker.Checker) bool {
	if typeChecker.IsArrayType(typ) || checker.IsTupleType(typ) {
		return true
	}
	if typ.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown) != 0 {
		return true
	}
	if typ.IsUnion() {
		for _, member := range typ.Types() {
			if anyMayBeArray(member, typeChecker) {
				return true
			}
		}
	}
	return false
}

// Whether the field can hold an array, including when the row type gives no evidence either way.
func fieldMayBeArray(row *checker.Type, field string, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetPropertyOfType(row, field)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return true
	}
	for _, declaration := range symbol.Declarations {
		if anyMayBeArray(typeChecker.GetTypeAtLocation(declaration), typeChecker) {
			return true
		}
	}
	return false
}

// A field JavaScript reads from the loaded row that the database also stores: not a getter, method or transient/virtual field.
func storedField(source model.RowSource, call *ast.Node, row *checker.Type, field string, typeChecker *checker.Checker) bool {
	if row == nil || row.Flags()&checker.TypeFlagsAny != 0 {
		return false
	}
	if column := ormtypeorm.TypeormReadableColumn(row, field, typeChecker); column != nil {
		return *column
	}
	if source.Library == "MikroORM" {
		if column := mikroOrmReadableColumn(row, field, typeChecker); column != nil {
			return *column
		}
	}
	if source.Library == "Sequelize" {
		if column := sequelizeReadableColumn(call, field, typeChecker); column != nil {
			return *column
		}
	}
	// A document equality also matches array elements (`{ tags: 'a' }` matches `['a']`), so the query
	// predicate matches more rows than the JavaScript test unless the field cannot hold an array.
	if (source.Library == "MongoDB" || source.Library == "Mongoose") && fieldMayBeArray(row, field, typeChecker) {
		return false
	}
	symbol := typeChecker.GetPropertyOfType(row, field)
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if ast.IsGetAccessorDeclaration(declaration) || ast.IsMethodDeclaration(declaration) || ast.IsMethodSignatureDeclaration(declaration) {
			return false
		}
	}
	return true
}

// `sort((a, b) => a.field - b.field)` sorts ascending; the mirrored comparator sorts descending.
func sortDirection(sort *ast.Node, typeChecker *checker.Checker) string {
	call := tsx.Parent(tsx.Parent(sort))
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) == 0 {
		return ""
	}
	callback := ast.SkipOuterExpressions(tsx.Arguments(call)[0], ast.OEKAll)
	if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return ""
	}
	body := tsx.Unreparse(callback.Body())
	if ast.IsBlock(body) {
		statements := tsx.Statements(body)
		if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) {
			return ""
		}
		body = tsx.Unreparse(statements[0].Expression())
	}
	if body == nil {
		return ""
	}
	difference := ast.SkipOuterExpressions(body, ast.OEKAll)
	parameters := tsx.Parameters(callback)
	if !ast.IsBinaryExpression(difference) || difference.AsBinaryExpression().OperatorToken.Kind != ast.KindMinusToken || len(parameters) < 2 {
		return ""
	}
	first, second := parameters[0].Name(), parameters[1].Name()
	if !ast.IsIdentifier(first) || !ast.IsIdentifier(second) || first.Text() == second.Text() {
		return ""
	}
	left := ast.SkipOuterExpressions(difference.AsBinaryExpression().Left, ast.OEKAll)
	right := ast.SkipOuterExpressions(difference.AsBinaryExpression().Right, ast.OEKAll)
	// Subtraction coerces unknown values, which may not match database ordering.
	if !queryloopsquery.NumericSortOperand(left, typeChecker) || !queryloopsquery.NumericSortOperand(right, typeChecker) {
		return ""
	}
	if !ast.IsPropertyAccessExpression(left) || !ast.IsPropertyAccessExpression(right) || left.Name().Text() != right.Name().Text() {
		return ""
	}
	leftReceiver, rightReceiver := tsx.Unreparse(left.Expression()), tsx.Unreparse(right.Expression())
	if !ast.IsIdentifier(leftReceiver) || !ast.IsIdentifier(rightReceiver) {
		return ""
	}
	if leftReceiver.Text() == first.Text() && rightReceiver.Text() == second.Text() {
		return "ASC"
	}
	if leftReceiver.Text() == second.Text() && rightReceiver.Text() == first.Text() {
		return "DESC"
	}
	return ""
}

func reportClientSide(source model.RowSource, call, result *ast.Node, clientSide *queryloopsquery.ClientSideQueryResult, context *rule.Context) {
	library := source.Library
	if source.Projected || source.Joined || !storedField(source, call, rowType(result, context.Checker), clientSide.Field, context.Checker) {
		return
	}
	if clientSide.Method.Text() == "filter" {
		if ormresolverslibrary.FiltersField(source, clientSide.Field, clientSide.Value, context.Checker) {
			return
		}
		hasOrFilter := false
		for _, term := range source.Filters {
			if term.Kind == "or" {
				hasOrFilter = true
				break
			}
		}
		context.Report(clientSide.Method, "orm-filter-materialization",
			"This "+string(library)+" query loads rows that JavaScript then filters by one field. Move the test into the query, for example "+filterAdvice(library, clientSide.Field, len(source.Filters) > 0, hasOrFilter)+"; check NULL handling, collation and comparison semantics.", "", nil)
		return
	}
	direction := sortDirection(clientSide.Method, context.Checker)
	if direction == "" {
		return
	}
	context.Report(clientSide.Method, "orm-top-k-materialization",
		"This "+string(library)+" query loads all rows that JavaScript then sorts and truncates. Sort and limit in the query, for example "+topKAdvice(library, clientSide.Field, direction == "ASC")+". Retain the existing query order as tie-break keys and preserve NULL and NaN ordering.", "", nil)
}

func reportRowReads(call, result *ast.Node, context *rule.Context) {
	var length *ast.Node
	if ast.IsAwaitExpression(result) {
		length = ormresolverslibrary.LengthRead(result)
	}
	first := queryloopsquery.FirstElementRead(result)
	if first == nil {
		first = DestructuredFirst(result)
	}
	var clientSide *queryloopsquery.ClientSideQueryResult
	if ast.IsAwaitExpression(result) {
		clientSide = queryloopsquery.ClientSideQuery(result, context.Checker)
	}
	if length == nil && first == nil && clientSide == nil {
		return
	}
	source := ormresolverssql.RowSource(call, context, length != nil && first == nil && clientSide == nil)
	if source == nil {
		return
	}
	sqlite := source.Library == "better-sqlite3"
	counting := countAdvice(source.Library)
	// Knex, Kysely, Drizzle, Objection and Sequelize always set aggregated, including false.
	// For every other library the projected fallback is false.
	aggregate := source.Aggregated
	// A projection can aggregate (`select({ total: count() })`), so its row count is not a plain count.
	if length != nil && counting != "" && !source.Joined && !aggregate {
		context.Report(length, "orm-count-materialization",
			"This "+string(source.Library)+" query loads every matching record only to read its length. "+counting+" so the database counts; check that scopes and the numeric result type still match.", "", nil)
	}
	if first != nil && !aggregate {
		pinsKey := func(row *checker.Type) *bool {
			if source.Library == "TypeORM" {
				return pinsTypeormRowKey(*source, row, context.Checker)
			}
			keys := withSchemaKeys(modelUniqueKeys(row, context.Checker), *source, schemaTableOf(*source, call, context.Checker))
			return ormresolverslibrary.PinsUniqueKey(*source, keys, context.Checker)
		}
		reportFirst := sqlite
		if !sqlite {
			pinned := pinsKey(rowType(result, context.Checker))
			reportFirst = pinned != nil && !*pinned
		}
		if reportFirst {
			advice := firstAdvice(source.Library)
			if source.Library == "TypeORM" && source.Method.Text() == "findBy" {
				advice = typeormFindByAdvice
			}
			context.Report(source.Method, "orm-first-materialization",
				"This "+string(source.Library)+" query loads every matching row but only the first is read. "+advice, "", nil)
		}
	}
	if clientSide != nil && !sqlite {
		reportClientSide(*source, call, result, clientSide, context)
	}
}

// CheckRowReads is checkRowReads of row-materialization.ts. The order table lists its first statement,
// checkCountForExistence, as its own entry (orm/row-materialization#checkRowReads:count-for-existence, owned by
// R-perf-orm-prisma), so the registered entry runs only the rest and the count is not reported twice.
func CheckRowReads(context *rule.Context, call *ast.Node) {
	ormprisma.CheckCountForExistence(call, context)
	checkRowReadsAfterExistence(context, call)
}

func checkRowReadsAfterExistence(context *rule.Context, call *ast.Node) {
	access := tsx.Unreparse(call.Expression())
	// better-sqlite3 reads synchronously, so its result is the call itself.
	result := queryloopsquery.AwaitedResult(call)
	if result == nil && ast.IsPropertyAccessExpression(access) && access.Name().Text() == "all" {
		result = call
	}
	if result != nil {
		reportRowReads(call, result, context)
	}
}
