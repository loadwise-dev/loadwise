package ormormloop

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/ormresolverslibrary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormorm"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormtypeorm"
)

var selectExecutors = map[string]bool{
	"getMany": true, "getOne": true, "getOneOrFail": true, "getRawOne": true, "getRawMany": true, "getCount": true,
	"getExists": true, "getManyAndCount": true, "getRawAndEntities": true,
}
var repoReads = map[string]bool{
	"find": true, "findBy": true, "findByIds": true, "findOne": true, "findOneBy": true, "findOneById": true,
	"findOneOrFail": true, "findOneByOrFail": true, "findAndCount": true, "findAndCountBy": true, "count": true,
	"countBy": true, "exists": true, "existsBy": true,
}

// Each call is one statement; `save` of an entity array is already a batch, and the loop rules
// check that.
var typeormWrites = map[string]bool{
	"save": true, "insert": true, "update": true, "delete": true, "upsert": true, "increment": true,
	"decrement": true, "softDelete": true, "remove": true, "softRemove": true, "restore": true, "recover": true,
}
var typeormRawOwners = map[string]bool{
	"TypeORM": true, "TypeORM EntityManager": true, "TypeORM DataSource": true, "TypeORM QueryRunner": true,
}
var rowChangingSql = jsre.MustCompile(`^\s*(?:update|delete)\b`, "i")
var sequelizeReads = map[string]bool{
	"findAll": true, "findOne": true, "findByPk": true, "findAndCountAll": true, "count": true, "min": true,
	"max": true, "sum": true,
}
var mongoReads = map[string]bool{
	"aggregate": true, "find": true, "findOne": true, "findById": true, "exists": true, "countDocuments": true,
	"estimatedDocumentCount": true, "distinct": true,
}
var mongoModifiers = map[string]bool{
	"lean": true, "where": true, "select": true, "sort": true, "limit": true, "skip": true, "populate": true,
	"session": true, "collation": true, "hint": true, "maxTimeMS": true, "setOptions": true,
}
var mongoTerminals = map[string]bool{"exec": true, "then": true, "catch": true, "finally": true}
var knexReads = map[string]bool{
	"select": true, "first": true, "from": true, "table": true, "where": true, "andWhere": true, "whereIn": true,
	"whereNull": true, "whereNotNull": true, "join": true, "leftJoin": true, "orderBy": true, "groupBy": true,
	"distinct": true, "limit": true, "offset": true, "pluck": true, "count": true, "clone": true,
}

// The loop library operations declare a set of the same name and content.
var ormQueriesKyselyExecutors = map[string]bool{"execute": true, "executeTakeFirst": true, "executeTakeFirstOrThrow": true}
var mikroOrmReads = map[string]bool{
	"find": true, "findOne": true, "findOneOrFail": true, "findAll": true, "findAndCount": true, "count": true,
}
var payloadReads = map[string]bool{
	"find": true, "findByID": true, "findGlobal": true, "findVersions": true, "findVersionByID": true, "count": true,
}

// How each owner reads many keys in one call, for the read message.
var batchReadExamples = map[string]string{
	"Knex":             "`whereIn(column, ids)`",
	"MikroORM":         "`{ id: ids }`, which MikroORM reads as `$in`",
	"Payload":          "`where: { id: { in: ids } }`",
	"DynamoDB":         "`BatchGetItem` or `BatchGetCommand` in supported batch sizes, retrying unprocessed keys",
	"Supabase":         "one bounded PostgREST `.in(column, ids)` read",
	"Objection":        "`findByIds(ids)` or `whereIn(column, ids)`",
	"mysql2":           "`WHERE id IN (?)` bound to the id array",
	"MongoDB":          "`{ _id: { $in: ids } }`",
	"postgres.js":      "`where id = any(${ids})`",
	"@vercel/postgres": "`where id = any(${ids})`",
	"Neon":             "`where id = any(${ids})`",
}

// Prepared `execute()` does not expand an array bound to one placeholder.
const mysqlPreparedRead = "`WHERE id IN (?, ?, ...)` with one placeholder per id"

// ORMs whose project models are recognised from source when the package types are missing (reduced
// precision).
var modelFallbackOwners = map[model.ModelFamily]string{
	model.ModelFamilyTypeorm:   "TypeORM",
	model.ModelFamilyMongoose:  "Mongoose Model",
	model.ModelFamilySequelize: "Sequelize",
	model.ModelFamilyKnex:      "Knex",
	model.ModelFamilyKysely:    "Kysely",
}

// Owners whose batching is read from the SQL text or template instead of an array argument.
var sqlTextOwners = map[string]bool{"mysql2": true, "postgres.js": true, "@vercel/postgres": true, "Neon": true}

const unknownWriteShapeReason = "The ORM package is not installed, so the written value may already be a list saved in one statement."

// Every property call reaches this gate. Merge the static method sets once
// so unrelated names need just one lookup.
var candidateNames = buildCandidateNames()

func buildCandidateNames() map[string]bool {
	names := mergeNameSets(
		selectExecutors, repoReads, typeormWrites, sequelizeReads, mongoReads, mongoModifiers, mongoTerminals,
		knexReads, ormQueriesKyselyExecutors, mikroOrmReads, payloadReads, libraryMethodNames,
		map[string]bool{"findOrCreate": true, "del": true, "query": true, "get": true, "search": true, "send": true},
	)
	for name := range requestnode.SupabaseReadSteps.All {
		names[name] = true
	}
	return names
}

func isCandidateName(name string) bool {
	return candidateNames[name]
}

var knexPackages = []string{"knex"}
var knexBuilders = []string{"QueryBuilder"}
var simpleColumn = jsre.MustCompile(`^(?:[a-z_]\w*\.)?(?:[a-z_]\w*|\*)$`, "i")

func isLiteralKeyword(kind ast.Kind) bool {
	return kind == ast.KindTrueKeyword || kind == ast.KindFalseKeyword || kind == ast.KindNullKeyword
}

func simpleMongoFilter(call *ast.Node) bool {
	callArguments := astkit.Arguments(call)
	if len(callArguments) == 0 {
		return true
	}
	filter := callArguments[0]
	if len(callArguments) != 1 || !ast.IsObjectLiteralExpression(filter) {
		return false
	}
	// Filters with server-specific operators (e.g. $near) can require a different count query.
	for _, property := range filter.Properties() {
		shorthand := ast.IsShorthandPropertyAssignment(property)
		if !ast.IsPropertyAssignment(property) && !shorthand {
			return false
		}
		name := property.Name()
		if !ast.IsIdentifier(name) && !ast.IsStringLiteral(name) {
			return false
		}
		if strings.HasPrefix(name.Text(), "$") {
			return false
		}
		if shorthand {
			continue
		}
		initializer := tsx.Unreparse(property.Initializer())
		if !ast.IsIdentifier(initializer) && !ast.IsStringLiteral(initializer) && !ast.IsNumericLiteral(initializer) &&
			!isLiteralKeyword(initializer.Kind) {
			return false
		}
	}
	return true
}

// methodOwnerText is `methodOwner(name, checker)` with "" for undefined.
func methodOwnerText(name *ast.Node, typeChecker *checker.Checker) string {
	owner := relcore.MethodOwner(name, typeChecker)
	if owner == nil {
		return ""
	}
	return *owner
}

// countsModelFind: owner is "" for undefined.
func countsModelFind(call *ast.Node, callee *ast.Node, owner string, typeChecker *checker.Checker) bool {
	// Only transparent lean()/exec() links are allowed. A limit, skip or populated
	// query can change the cardinality or add work that the caller depends on.
	current := call
	currentCallee := callee
	for owner == "Mongoose Query" &&
		(currentCallee.Name().Text() == "lean" || currentCallee.Name().Text() == "exec") &&
		len(astkit.Arguments(current)) == 0 {
		receiver := skipOuterExpressions(currentCallee.Expression())
		if !ast.IsCallExpression(receiver) {
			return false
		}
		receiverCallee := tsx.Unreparse(receiver.Expression())
		if !ast.IsPropertyAccessExpression(receiverCallee) {
			return false
		}
		current = receiver
		currentCallee = receiverCallee
		owner = methodOwnerText(currentCallee.Name(), typeChecker)
	}
	return owner == "Mongoose Model" && currentCallee.Name().Text() == "find" && simpleMongoFilter(current)
}

func literalTable(call *ast.Node) bool {
	callArguments := astkit.Arguments(call)
	return len(callArguments) == 1 && ast.IsStringLiteralLike(callArguments[0])
}

// simpleBuilderSelect: owner is "" for undefined.
func simpleBuilderSelect(call *ast.Node, owner string, context *rule.Context) bool {
	selected := owner == "Knex"
	current := call
	for ast.IsCallExpression(current) {
		access := tsx.Unreparse(current.Expression())
		if owner == "Knex" && literalTable(current) && isPackageType(context, access, knexPackages, relcore.KnexDatabaseTypes) {
			return true
		}
		if !ast.IsPropertyAccessExpression(access) || methodOwnerText(access.Name(), context.Checker) != owner {
			return false
		}
		method := access.Name().Text()
		if owner == "Kysely" && method == "selectFrom" {
			return selected && literalTable(current)
		}
		if owner == "Knex" && (method == "from" || method == "table") {
			return literalTable(current) && isPackageType(context, access.Expression(), knexPackages, relcore.KnexDatabaseTypes)
		}
		if method == "select" && len(astkit.Arguments(current)) > 0 && allSimpleColumns(astkit.Arguments(current)) {
			selected = true
		} else if owner == "Kysely" && method == "selectAll" && len(astkit.Arguments(current)) == 0 {
			selected = true
		} else if method != "where" || len(astkit.Arguments(current)) < 2 || len(astkit.Arguments(current)) > 3 ||
			!ast.IsStringLiteralLike(astkit.Arguments(current)[0]) {
			return false
		}
		current = skipOuterExpressions(access.Expression())
	}
	return false
}

func allSimpleColumns(callArguments []*ast.Node) bool {
	for _, argument := range callArguments {
		if !ast.IsStringLiteralLike(argument) || !simpleColumn.Test(argument.Text()) {
			return false
		}
	}
	return true
}

// `save(rows)` or `delete(ids)` already writes a whole list in one statement, typically one group
// per iteration.
func writesList(call *ast.Node, owner, name string, context *rule.Context) bool {
	// Document updates can take an aggregation pipeline. Only a create payload
	// represents a document list here. The filter checks already cover $in.
	if owner == "MongoDB" || owner == "Mongoose Document" || (owner == "Mongoose Model" && name != "create") {
		return false
	}
	first := astkit.Argument(call, 0)
	if first != nil && isArrayType(first, context) {
		return true
	}
	// Manager overloads can name the entity before the payload or criteria.
	second := astkit.Argument(call, 1)
	return (owner == "TypeORM EntityManager" || owner == "MikroORM") && second != nil && isArrayType(second, context)
}

// Without the ORM's types a written value of unknown shape may already be a whole list.
func isObjectLiteralArgument(call *ast.Node) bool {
	first := astkit.Argument(call, 0)
	return first != nil && ast.IsObjectLiteralExpression(skipOuterExpressions(first))
}

// `query('UPDATE ...')`: a raw statement that changes rows, read from its literal text.
func changesRows(call *ast.Node) bool {
	text := skipOuterExpressions(astkit.Argument(call, 0))
	if text == nil {
		return false
	}
	if ast.IsStringLiteralLike(text) {
		return rowChangingSql.Test(text.Text())
	}
	return ast.IsTemplateExpression(text) && rowChangingSql.Test(text.AsTemplateExpression().Head.Text())
}

// A filter that already names a list of keys, such as one chunk of ids, reads them all in one call.
// MikroORM treats any array value as `$in`; Payload spells it `{ in: ids }`.
func readsKeyList(call *ast.Node, owner string, context *rule.Context) bool {
	for _, argument := range astkit.Arguments(call) {
		if hasKeyList(argument, owner == "MikroORM", context, 0) {
			return true
		}
	}
	return false
}

// resolvedOrmOwner is ResolvedOrmOwner; owner is "" for undefined.
type resolvedOrmOwner struct {
	owner                string
	recognisedFromSource bool
}

// resolveOrmOwner: propertyAccess and member are nil where the TS has undefined.
func resolveOrmOwner(access *ast.Node, propertyAccess *ast.Node, member *ast.Node, context *rule.Context) resolvedOrmOwner {
	owner := ""
	var symbol *ast.Symbol
	if member != nil {
		symbol = context.Checker.GetSymbolAtLocation(member)
		if declared := relcore.SymbolOwner(symbol); declared != nil {
			owner = *declared
		}
	}
	if propertyAccess != nil && symbol == nil {
		if declared := relcore.DeclaredTypeormOwner(tsx.Unreparse(propertyAccess.Expression()), context.Checker); declared != nil {
			owner = *declared
		}
	}
	// A source-only MikroORM stub can declare the method outside node_modules, so the declared
	// receiver type decides even when the member resolves.
	if propertyAccess != nil && owner == "" {
		if declared := relcore.DeclaredMikroOrmOwner(tsx.Unreparse(propertyAccess.Expression()), context.Checker, nil); declared != nil {
			owner = *declared
		}
	}
	recognisedFromSource := member != nil && owner == "" && symbol == nil
	if recognisedFromSource {
		owner = ""
		if fallback := perfanalysis.ModelFallback(context.FS(), access, context.Checker); fallback != nil {
			owner = modelFallbackOwners[fallback.Orm]
		}
	}
	return resolvedOrmOwner{owner: owner, recognisedFromSource: recognisedFromSource}
}

// typeormReadFacts is TypeormReadFacts; rowMap is nil for undefined or false and exists is "" for undefined.
type typeormReadFacts struct {
	propertyAccess *ast.Node
	owner          string
	rowMap         *ast.Node
	exists         string
	repeated       bool
}

func reportTypeormRead(call *ast.Node, facts typeormReadFacts, context *rule.Context) {
	propertyAccess := facts.propertyAccess
	receiverOwnsProperty := func(property string) bool {
		receiverType := context.Checker.GetTypeAtLocation(tsx.Unreparse(propertyAccess.Expression()))
		if receiverType == nil {
			return false
		}
		owner := relcore.SymbolOwner(context.Checker.GetPropertyOfType(receiverType, property))
		return owner != nil && *owner == facts.owner
	}
	if facts.rowMap != nil && propertyAccess != nil && receiverOwnsProperty("findBy") {
		ormtypeorm.CheckTypeormProjection(call, facts.rowMap, context)
	}
	if facts.exists != "" && propertyAccess != nil && !facts.repeated && receiverOwnsProperty(facts.exists) {
		context.Report(
			propertyAccess.Name(),
			"typeorm-existence-materialization",
			"This read hydrates entities only to test existence. Use `Repository."+facts.exists+"()` with the same filter; entity-load hooks and subscribers will not run.",
			"", nil,
		)
	}
}

const defaultWriteAdvice = "Write the rows in one statement where the per-row values allow it (for example `insert(rows)`, `save(entities)` in chunks, or `update({ id: In(ids) }, values)` when every row gets the same change); keep per-row hooks, ordering and transaction."

func oneStatement(example string) string {
	return "Write the rows in one statement where the per-row values allow it (for example " + example + "); keep per-row hooks, ordering and transaction."
}

// Inserts batch into `insertMany()`; updates and deletes need their own bulk form.
var documentInserts = map[string]bool{"create": true, "insertOne": true}
var documentInsertAdvice = oneStatement("`insertMany(docs)`, or `bulkWrite(operations)` with `insertOne` steps")

// `@vercel/postgres` and Neon tags bind each value as a parameter, without postgres.js `sql(rows)`.
var sqlTagWriteAdvice = oneStatement(
	"`insert into t (a, b) select * from unnest(${as}, ${bs})`, or `update ... where id = any(${ids})` when every row gets the same change",
)
var writeAdvice = map[string]string{
	"Knex": "Review a set-based write only if it preserves per-row values, filters, update order and transaction.",
	"Sequelize": oneStatement(
		"`bulkCreate(rows, { individualHooks: true })` when per-row create hooks must still run, or `update(values, { where: { id: ids } })` when every row gets the same change",
	),
	"Mongoose Model": oneStatement(
		"`bulkWrite(operations)` built from the per-item updates or deletes, or `updateMany({ _id: { $in: ids } }, change)` / `deleteMany({ _id: { $in: ids } })` when every document gets the same change",
	),
	"Mongoose Document": oneStatement("`bulkWrite(operations)` built from the changed documents"),
	"MikroORM": oneStatement(
		"`persist()` every entity and `flush()` once, `insertMany(rows)`, or `nativeUpdate(Entity, { id: ids }, values)` when every row gets the same change",
	),
	"Kysely": oneStatement(
		"`insertInto(table).values(rows)`, or one `updateTable(table)` with `where('id', 'in', ids)` when every row gets the same change",
	),
	"Objection": oneStatement(
		"`insert(rows)` (one statement on PostgreSQL only), or `patch(values).whereIn('id', ids)` when every row gets the same change",
	),
	"mysql2": oneStatement(
		"`INSERT INTO t (a, b) VALUES ?` bound to an array of row arrays, or `UPDATE ... WHERE id IN (?)` when every row gets the same change",
	),
	"MongoDB": oneStatement(
		"`bulkWrite(operations)` built from the per-item updates or deletes, or `updateMany({ _id: { $in: ids } }, change)` / `deleteMany({ _id: { $in: ids } })` when every document gets the same change",
	),
	"postgres.js": oneStatement(
		"`insert into t ${sql(rows)}`, or `update ... where id = any(${ids})` when every row gets the same change",
	),
	"@vercel/postgres": sqlTagWriteAdvice,
	"Neon":             sqlTagWriteAdvice,
}
var mysqlPreparedWriteAdvice = oneStatement(
	"`INSERT INTO t (a, b) VALUES (?, ?), (?, ?)` with one placeholder group per row, or `UPDATE ... WHERE id IN (?, ?, ...)` with one placeholder per id, because prepared `execute()` does not expand arrays",
)

func writeAdviceFor(owner string, name string) string {
	if (owner == "Mongoose Model" || owner == "MongoDB") && documentInserts[name] {
		return documentInsertAdvice
	}
	if owner == "mysql2" && name == "execute" {
		return mysqlPreparedWriteAdvice
	}
	if advice, found := writeAdvice[owner]; found {
		return advice
	}
	return defaultWriteAdvice
}

// loopQueryFacts is LoopQueryFacts; writeCall and reportAt are nil and reason is "" where the TS leaves them undefined.
type loopQueryFacts struct {
	owner                string
	name                 string
	write                bool
	writeCall            *ast.Node
	recognisedFromSource bool
	reportAt             *ast.Node
	reason               string
}

// reportLoopQuery: call is a CallExpression or a TaggedTemplateExpression.
func reportLoopQuery(call *ast.Node, facts loopQueryFacts, context *rule.Context) {
	owner, name, write := facts.owner, facts.name, facts.write
	isCall := ast.IsCallExpression(call)
	var access *ast.Node
	if isCall {
		access = tsx.Unreparse(call.Expression())
	} else {
		access = tsx.Unreparse(call.AsTaggedTemplateExpression().Tag)
	}
	var member *ast.Node
	if ast.IsPropertyAccessExpression(access) {
		member = access.Name()
	}
	writeTarget := call
	if facts.writeCall != nil {
		writeTarget = facts.writeCall
	}
	if (write && name != "query" && !sqlTextOwners[owner] && isCall && writesList(writeTarget, owner, name, context)) ||
		ormorm.IsSequentialByDesign(call, collections.FindRepeatOwner(call, context.Checker)) ||
		(strings.HasPrefix(owner, "TypeORM") && isCall && ormresolverslibrary.PassesInBatch(call, context.Checker)) ||
		!queryloopsquery.ShouldReportLoopQuery(call, context.Checker, model.LoopQueryOptions{Family: owner, Method: name}) {
		return
	}
	operation := "This " + owner + " query"
	if isCall {
		operation = owner
		if name != "" {
			operation += "." + name
		}
		operation += "()"
	}
	var batchRead string
	if owner == "Elasticsearch" || owner == "OpenSearch" {
		if name == "get" {
			batchRead = "`mget`"
		} else {
			batchRead = "`msearch`"
		}
	} else if owner == "mysql2" && name == "execute" {
		batchRead = mysqlPreparedRead
	} else if example, found := batchReadExamples[owner]; found {
		batchRead = example
	} else {
		batchRead = "`In(ids)` or `$in`"
	}
	cost := "adding a round trip each time."
	// Started together through a Promise combinator, the calls overlap instead of adding up.
	if combinator, ok := collections.PromiseCombinatorOf(collections.FindRepeatOwner(call, context.Checker), context.Checker); ok {
		cost = "`Promise." + combinator + "` starts them at once, so the waits overlap, but each item still costs its own round trip and pooled connection."
	}
	reportAt := facts.reportAt
	if reportAt == nil {
		reportAt = member
	}
	if reportAt == nil {
		reportAt = access
	}
	var message string
	if write {
		message = operation + " runs one write per item, " + cost + " " + writeAdviceFor(owner, name)
	} else {
		message = operation + " can run one database operation per item, " + cost + " For independent reads, fetch all keys at once (for example " + batchRead + ") and index the rows in a Map; keep per-item filters, ordering and transaction."
	}
	reason := facts.reason
	if reason == "" && facts.recognisedFromSource && write && isCall && !isObjectLiteralArgument(call) {
		reason = unknownWriteShapeReason
	}
	if reason == "" && !write && owner == "Kysely" && name == "execute" &&
		kyselyGroupedRead(call, collections.FindRepeatOwner(call, context.Checker), context) {
		message = "This Kysely read fetches a group of keys at once. Combine groups only when their target tables and filters match, and preserve lock order."
		reason = "The loop supplies the table name and the query already uses an IN list."
	}
	var details *rule.Object
	if reason == "" && !write && isCall && serialORMRead(call, owner, name, context) {
		details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.SerialORMRead)
	}
	context.Report(reportAt, "orm-query-in-loop", message, reason, details)
}

// A grouped read can already combine all keys for each table. An IN list alone
// does not prove this: the loop must supply the table, too.
func kyselyGroupedRead(call *ast.Node, owner model.RepeatOwner, context *rule.Context) bool {
	if owner == nil || !ast.IsForOfStatement(owner) {
		return false
	}
	hasList := false
	for step := call; ast.IsCallExpression(step); {
		access := skipOuterExpressions(step.Expression())
		if !ast.IsPropertyAccessExpression(access) {
			return false
		}
		switch access.Name().Text() {
		case "selectFrom":
			return hasList && tableFromIteration(astkit.Argument(step, 0), owner, context.Checker)
		case "where":
			arguments := astkit.Arguments(step)
			if len(arguments) == 3 && ast.IsStringLiteralLike(arguments[1]) && arguments[1].Text() == "in" {
				hasList = hasList || groupKeyList(arguments[2], owner, context)
			}
		case "execute", "select", "selectAll", "distinct", "orderBy", "forUpdate", "forNoKeyUpdate", "forShare", "forKeyShare":
		default:
			return false
		}
		step = skipOuterExpressions(access.Expression())
	}
	return false
}

func groupKeyList(expression, owner *ast.Node, context *rule.Context) bool {
	value := skipOuterExpressions(expression)
	if ast.IsIdentifier(value) {
		if initializer := collections.LocalInitializer(value, owner, context.Checker); initializer != nil {
			value = skipOuterExpressions(initializer)
		}
	}
	if ast.IsArrayLiteralExpression(value) {
		elements := value.Elements()
		return len(elements) == 1 && ast.IsSpreadElement(elements[0])
	}
	return isArrayType(value, context)
}

func tableFromIteration(table, owner *ast.Node, typeChecker *checker.Checker) bool {
	value := skipOuterExpressions(table)
	if value == nil {
		return false
	}
	if ast.IsIdentifier(value) {
		if initializer := collections.LocalInitializer(value, owner, typeChecker); initializer != nil {
			value = skipOuterExpressions(initializer)
		}
	}
	for value != nil && (ast.IsPropertyAccessExpression(value) || ast.IsCallExpression(value) || ast.IsYieldExpression(value)) {
		value = skipOuterExpressions(value.Expression())
	}
	if value == nil || !ast.IsIdentifier(value) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(value)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	bindings := owner.Initializer()
	return tsx.FindAncestor(symbol.ValueDeclaration, func(node *ast.Node) bool { return node == bindings }) != nil
}

// queryShape is QueryShape; propertyAccess, length and rowMap are nil and exists is "" where the TS leaves them
// undefined or false, and owner is "" for undefined.
type queryShape struct {
	propertyAccess *ast.Node
	name           string
	owner          string
	length         *ast.Node
	callableTable  bool
	rowMap         *ast.Node
	exists         string
	repeated       bool
}

// queryExecution is QueryExecution; name is "" for undefined, countMethod is "" for undefined and owner is "" for
// undefined.
type queryExecution struct {
	name        string
	writeCall   *ast.Node
	owner       string
	executes    bool
	countMethod string
	write       bool
	reason      string
}

func classifyKysely(shape queryShape, context *rule.Context) queryExecution {
	countable := shape.length != nil && shape.name == "execute" && shape.propertyAccess != nil &&
		simpleBuilderSelect(skipOuterExpressions(shape.propertyAccess.Expression()), shape.owner, context)
	execution := queryExecution{owner: shape.owner, executes: true}
	if countable {
		execution.countMethod = "COUNT(*)"
	}
	return execution
}

func classifyKnexRead(call *ast.Node, shape queryShape, context *rule.Context) queryExecution {
	owner := "Knex"
	countable := shape.length != nil && simpleBuilderSelect(call, owner, context)
	execution := queryExecution{owner: owner, executes: queryloopsquery.ConsumesLazyQuery(call, context.Checker)}
	if countable {
		execution.countMethod = "COUNT(*)"
	}
	return execution
}

func classifyTypeormRead(call *ast.Node, shape queryShape, context *rule.Context) queryExecution {
	owner := "TypeORM"
	reportTypeormRead(call, typeormReadFacts{
		propertyAccess: shape.propertyAccess, owner: owner, rowMap: shape.rowMap, exists: shape.exists, repeated: shape.repeated,
	}, context)
	countMethod := ""
	if shape.length != nil && shape.name == "find" && ormtypeorm.IsWhereOnlyOptions(call) {
		countMethod = "Repository.count()"
	}
	if shape.length != nil && shape.name == "findBy" && len(astkit.Arguments(call)) == 1 {
		countMethod = "Repository.countBy()"
	}
	return queryExecution{owner: owner, executes: true, countMethod: countMethod}
}

func classifyMongoose(call *ast.Node, shape queryShape, context *rule.Context) queryExecution {
	name, owner := shape.name, shape.owner
	executes := owner == "Mongoose Query" && mongoTerminals[name]
	if !executes && (mongoReads[name] || (owner == "Mongoose Query" && mongoModifiers[name])) {
		executes = queryloopsquery.ConsumesLazyQuery(call, context.Checker)
	}
	if executes && owner == "Mongoose Query" {
		if write := chainedMongooseWrite(call, context); write != nil {
			return queryExecution{
				name: write.name, writeCall: write.writeCall, executes: write.executes, owner: "Mongoose Model", write: true,
			}
		}
	}
	if executes {
		executes = !mongooseReadHasKeys(call, context)
	}
	countable := shape.length != nil && shape.propertyAccess != nil && countsModelFind(call, shape.propertyAccess, owner, context.Checker)
	execution := queryExecution{owner: owner, executes: executes}
	if countable {
		execution.countMethod = "Model.countDocuments()"
	}
	return execution
}

func classifyExecution(call *ast.Node, shape queryShape, context *rule.Context) queryExecution {
	propertyAccess, name, owner := shape.propertyAccess, shape.name, shape.owner
	none := queryExecution{owner: owner}
	if library := libraryLoopOperation(call, owner, name, context); library != nil {
		none.executes = library.executes
		none.write = library.write
		none.reason = library.reason
		return none
	}
	if owner == "Kysely" && ormQueriesKyselyExecutors[name] {
		return classifyKysely(shape, context)
	}
	if owner == "" && shape.repeated && name == "findOne" && propertyAccess != nil && ast.IsIdentifier(propertyAccess.Expression()) &&
		pickedKnexRead(call, propertyAccess.Expression(), context.Checker) {
		return queryExecution{owner: "Knex", name: "first", executes: true}
	}
	if (owner == "Knex" && knexReads[name]) ||
		(shape.callableTable && isPackageType(context, call.Expression(), knexPackages, relcore.KnexDatabaseTypes)) {
		return classifyKnexRead(call, shape, context)
	}
	if (name == "then" || name == "catch" || name == "finally") && propertyAccess != nil &&
		isPackageType(context, propertyAccess.Expression(), knexPackages, knexBuilders) {
		// Knex exposes these methods via Pick<Promise<T>, ...>; their symbol belongs
		// to the standard library, so verify the receiver instead.
		none.owner = "Knex"
		none.executes = true
		return none
	}
	if owner == "TypeORM SelectQueryBuilder" && selectExecutors[name] {
		none.executes = true
		return none
	}
	if owner == "Sequelize" && name == "findOrCreate" {
		none.executes = true
		none.write = true
		return none
	}
	if owner == "TypeORM" && repoReads[name] {
		return classifyTypeormRead(call, shape, context)
	}
	// `manager.findOneBy(User, { id })`: the same reads with the entity named first.
	if owner == "TypeORM EntityManager" && repoReads[name] {
		none.executes = true
		return none
	}
	if ((owner == "TypeORM" || owner == "TypeORM EntityManager") && typeormWrites[name]) ||
		(owner != "" && typeormRawOwners[owner] && name == "query" && changesRows(call)) {
		none.executes = true
		none.write = true
		return none
	}
	if (owner == "MikroORM" && mikroOrmReads[name]) || (owner == "Payload" && payloadReads[name]) {
		none.executes = !readsKeyList(call, owner, context)
		return none
	}
	if owner == "Sequelize" && sequelizeReads[name] {
		countable := shape.length != nil && name == "findAll" && ormtypeorm.IsWhereOnlyOptions(call)
		none.executes = !sequelizeWhereHasKeys(call, context)
		if countable {
			none.countMethod = "Model.count()"
		}
		return none
	}
	if owner == "Mongoose Model" || owner == "Mongoose Query" {
		return classifyMongoose(call, shape, context)
	}
	return none
}

func performanceContext(context *rule.Context) *model.PerformanceRuleContext {
	return &model.PerformanceRuleContext{Context: context, IsRepeated: func(node *ast.Node) bool {
		return collections.IsRepeated(node, context.Checker)
	}}
}

func CheckOrmQuery(call *ast.Node, context *rule.Context) {
	access := tsx.Unreparse(call.Expression())
	var propertyAccess, member *ast.Node
	if ast.IsPropertyAccessExpression(access) {
		propertyAccess = access
		member = access.Name()
	}
	callableTable := member == nil && ast.IsIdentifier(access) && literalTable(call)
	if !(member != nil && isCandidateName(member.Text())) && !callableTable {
		return
	}
	name := ""
	if member != nil {
		name = member.Text()
	}
	awaited := queryloopsquery.AwaitedResult(call)
	length := ormresolverslibrary.LengthRead(awaited)
	exists := ormresolverslibrary.ExistenceUse(call, awaited, name, context.Checker)
	var rowMap *ast.Node
	if name == "find" && awaited != nil && ormtypeorm.IsWhereOnlyOptions(call) {
		rowMap = ormtypeorm.ReturnedRowMap(awaited)
	}
	if callableTable && length == nil && !queryloopsquery.ConsumesLazyQuery(call, context.Checker) {
		return
	}
	repeated := collections.IsRepeated(call, context.Checker)
	if length == nil && !repeated && exists == "" && rowMap == nil {
		return
	}
	if repeated {
		if knexOperation := relcore.ConsumedKnexLoopOperation(call, context); knexOperation != nil {
			if !knexOperation.Batched {
				reportLoopQuery(knexOperation.Call, loopQueryFacts{
					owner: "Knex", name: knexOperation.Name, write: knexOperation.Write, writeCall: knexOperation.WriteCall,
					recognisedFromSource: false, reportAt: knexOperation.ReportAt,
				}, context)
			}
			return
		}
	}
	if repeated && propertyAccess != nil {
		if read := requestnode.DatastoreRead(call, propertyAccess, performanceContext(context)); read != nil {
			if !requestnode.SkipsDatastoreRead(call, *read, context.Checker) {
				reportLoopQuery(call, loopQueryFacts{owner: read.Owner, name: name, write: false, recognisedFromSource: false}, context)
			}
			return
		}
	}
	resolved := resolveOrmOwner(access, propertyAccess, member, context)
	execution := classifyExecution(call, queryShape{
		propertyAccess: propertyAccess, name: name, owner: resolved.owner, length: length, callableTable: callableTable,
		rowMap: rowMap, exists: exists, repeated: repeated,
	}, context)
	operation := execution.name
	if operation == "" {
		operation = name
	}
	if repeated && execution.executes && execution.owner != "" {
		reportLoopQuery(call, loopQueryFacts{
			owner: execution.owner, name: operation, write: execution.write, writeCall: execution.writeCall,
			recognisedFromSource: resolved.recognisedFromSource, reason: execution.reason,
		}, context)
	}
	if execution.countMethod != "" && length != nil {
		context.Report(
			length,
			"orm-count-materialization",
			"This query loads every matching record only to read its length. Use `"+execution.countMethod+"` with the same filter so the database counts; check that scopes and the numeric result type still match.",
			"", nil,
		)
	}
}

// An awaited postgres.js `sql` tagged template runs one statement per loop item.
func CheckOrmTaggedQuery(node *ast.Node, context *rule.Context) {
	if !collections.IsRepeated(node, context.Checker) {
		return
	}
	if query := taggedLoopQuery(node, context); query != nil {
		reportLoopQuery(node, loopQueryFacts{owner: query.owner, write: query.write, name: "", recognisedFromSource: false}, context)
	}
}
