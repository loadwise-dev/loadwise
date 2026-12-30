package ormormloop

// Per-item operations of the ORMs and drivers whose loop calls orm-query-in-loop learned after its
// TypeORM, Knex and read paths: Sequelize, Mongoose and MikroORM writes, Kysely write builders,
// Objection query builders, mysql2, the MongoDB driver and postgres.js tagged templates.

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// libraryOperation is LibraryOperation: whether a loop call runs a statement, whether that statement writes, and why
// it needs review. reason is "" where the TS leaves it undefined.
type libraryOperation struct {
	executes bool
	write    bool
	reason   string
}

// `{ where: { relation: { id: { in: ids } } } }` nests the key list this deep.
const maxFilterDepth = 3

var listOperators = map[string]bool{"in": true, "$in": true}
var logicalOperators = map[string]bool{"$or": true, "$and": true, "$nor": true, "$not": true}

var sequelizeWrites = map[string]bool{
	"create": true, "update": true, "destroy": true, "upsert": true, "save": true, "increment": true, "decrement": true,
}

// Methods that return a lazy Query run only once awaited or executed; the others start at once.
var mongooseQueryWrites = map[string]bool{
	"updateOne": true, "updateMany": true, "replaceOne": true, "deleteOne": true, "deleteMany": true,
	"findOneAndUpdate": true, "findByIdAndUpdate": true, "findOneAndDelete": true, "findByIdAndDelete": true,
	"findOneAndReplace": true,
}
var mongooseSaves = map[string]bool{"create": true, "save": true}
var mongooseListReads = map[string]bool{"find": true, "countDocuments": true, "distinct": true}
var mikroOrmWrites = map[string]bool{
	"insert": true, "nativeInsert": true, "nativeUpdate": true, "nativeDelete": true, "upsert": true, "flush": true,
	"persistAndFlush": true, "removeAndFlush": true,
}
var kyselyWriteBuilders = map[string]bool{"InsertQueryBuilder": true, "UpdateQueryBuilder": true, "DeleteQueryBuilder": true}
var kyselyExecutors = map[string]bool{"execute": true, "executeTakeFirst": true, "executeTakeFirstOrThrow": true}
var objectionWrites = map[string]bool{
	"insert": true, "insertAndFetch": true, "insertGraph": true, "insertGraphAndFetch": true, "upsertGraph": true,
	"upsertGraphAndFetch": true, "patch": true, "patchAndFetch": true, "patchAndFetchById": true, "update": true,
	"updateAndFetch": true, "updateAndFetchById": true, "delete": true, "deleteById": true, "relate": true,
	"unrelate": true, "increment": true, "decrement": true,
}

// Objection query builders run when awaited; the outermost consumed step stands for the chain.
var objectionSteps = mergeNameSets(objectionWrites, map[string]bool{
	"query": true, "$query": true, "relatedQuery": true, "$relatedQuery": true, "findById": true, "findByIds": true,
	"findOne": true, "first": true, "where": true, "andWhere": true, "whereIn": true, "select": true, "orderBy": true,
	"limit": true, "offset": true, "page": true, "resultSize": true, "withGraphFetched": true,
	"withGraphJoined": true, "joinRelated": true, "throwIfNotFound": true, "returning": true,
})
var objectionBatchSteps = map[string]bool{
	"findByIds": true, "whereIn": true, "insert": true, "insertAndFetch": true, "insertGraph": true, "upsertGraph": true,
}
var mongoDriverReads = map[string]bool{"findOne": true, "countDocuments": true, "distinct": true, "toArray": true}
var mongoDriverWrites = map[string]bool{
	"insertOne": true, "updateOne": true, "updateMany": true, "replaceOne": true, "deleteOne": true, "deleteMany": true,
	"findOneAndUpdate": true, "findOneAndDelete": true, "findOneAndReplace": true,
}
var mysqlMethods = map[string]bool{"query": true, "execute": true}

// libraryMethodNames only ever feeds a membership test, so the order of the TS array does not matter.
var libraryMethodNames = mergeNameSets(
	sequelizeWrites, mongooseQueryWrites, mongooseSaves, mikroOrmWrites, objectionSteps, mongoDriverReads,
	mongoDriverWrites, mysqlMethods,
)

func mergeNameSets(sets ...map[string]bool) map[string]bool {
	merged := map[string]bool{}
	for _, set := range sets {
		for name := range set {
			merged[name] = true
		}
	}
	return merged
}

// A data-modifying `WITH ... UPDATE` writes too.
var writeSql = jsre.MustCompile(`^\s*(?:with\b[\s\S]*?\b)?(?:insert|update|delete|replace|merge|upsert)\b`, "i")

// Session, transaction and schema commands carry no per-item data, so there is nothing to fold into
// one statement.
var nonBatchableSql = jsre.MustCompile(
	`^\s*(?:set|reset|begin|start|commit|end|abort|rollback|savepoint|release|create|drop|alter|truncate|explain|listen|unlisten|notify|lock|unlock|use)\b`, "i")

// mysql2 `query()` expands an array bound to `IN (?)` into a list and nested arrays bound to
// `VALUES ?` into rows, so one statement already covers many items; prepared `execute()` does not.
var mysqlListPlaceholder = jsre.MustCompile(`\bin\s*\(\s*\?\s*\)|\bvalues\s*\?`, "i")

// The SQL right before an interpolated array that makes it a key list.
var listOperand = jsre.MustCompile(`\b(?:any|all)\s*\(\s*$`, "i")

const saveMiddlewareReason = "Mongoose `create()` and `save()` run save middleware, validation and defaults for each document; `insertMany()` and `bulkWrite()` skip save middleware, so check the hooks before batching."

func isArrayType(node *ast.Node, context *rule.Context) bool {
	typ := context.Checker.GetTypeAtLocation(node)
	if typ == nil {
		return false
	}
	symbol := typ.Symbol()
	if symbol == nil || (symbol.Name != "Array" && symbol.Name != "ReadonlyArray") {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(declaration)) {
			return true
		}
	}
	return false
}

func anyClauseHasKeyList(operand *ast.Node, anyArray bool, context *rule.Context, depth int) bool {
	for _, clause := range logicalClauses(operand) {
		if hasKeyList(clause, anyArray, context, depth) {
			return true
		}
	}
	return false
}

// A filter that already names a list of keys, such as one chunk of ids. `anyArray` is for ORMs that
// read any array value as `IN` (MikroORM, Sequelize); others spell it `in` or `$in`.
func hasKeyList(expression *ast.Node, anyArray bool, context *rule.Context, depth int) bool {
	value := skipOuterExpressions(expression)
	if depth > maxFilterDepth || !ast.IsObjectLiteralExpression(value) {
		return false
	}
	for _, property := range value.Properties() {
		if !ast.IsPropertyAssignment(property) {
			continue
		}
		name := property.Name()
		initializer := tsx.Unreparse(property.Initializer())
		if isLogicalOperator(name) {
			if anyClauseHasKeyList(initializer, anyArray, context, depth+1) {
				return true
			}
			continue
		}
		if ((anyArray || (!ast.IsComputedPropertyName(name) && listOperators[name.Text()])) &&
			isArrayType(initializer, context)) ||
			hasKeyList(initializer, anyArray, context, depth+1) {
			return true
		}
	}
	return false
}

// `$and: [{ id: { $in: chunk } }]` still names a batch inside one of its clauses; `$not` takes one clause.
func logicalClauses(initializer *ast.Node) []*ast.Node {
	value := skipOuterExpressions(initializer)
	if !ast.IsArrayLiteralExpression(value) {
		return []*ast.Node{value}
	}
	clauses := []*ast.Node{}
	for _, element := range value.Elements() {
		if !ast.IsSpreadElement(element) {
			clauses = append(clauses, tsx.Unreparse(element))
		}
	}
	return clauses
}

// `$or: [...]` and `[Op.or]: [...]` list alternative predicates, not keys.
func isLogicalOperator(name *ast.Node) bool {
	if ast.IsComputedPropertyName(name) {
		operator := skipOuterExpressions(name.Expression())
		return ast.IsPropertyAccessExpression(operator) && logicalOperators["$"+operator.Name().Text()]
	}
	return (ast.IsIdentifier(name) || ast.IsStringLiteral(name)) && logicalOperators[name.Text()]
}

// propertyValue returns nil where the TS returns undefined; expression may be nil.
func propertyValue(expression *ast.Node, name string) *ast.Node {
	value := skipOuterExpressions(expression)
	if value == nil || !ast.IsObjectLiteralExpression(value) {
		return nil
	}
	for _, candidate := range value.Properties() {
		if ast.IsPropertyAssignment(candidate) && !ast.IsComputedPropertyName(candidate.Name()) && candidate.Name().Text() == name {
			return tsx.Unreparse(candidate.Initializer())
		}
	}
	return nil
}

// The receivers of a builder chain, outermost first: `values()` and `execute()` for
// `db.insertInto(t).values(rows).execute()`.
func chainCalls(call *ast.Node) []*ast.Node {
	calls := []*ast.Node{}
	for current := call; ast.IsCallExpression(current); {
		calls = append(calls, current)
		callee := tsx.Unreparse(current.Expression())
		if !ast.IsPropertyAccessExpression(callee) {
			break
		}
		current = skipOuterExpressions(callee.Expression())
	}
	return calls
}

// stepName returns "" and false where the TS returns undefined.
func stepName(call *ast.Node) (name string, ok bool) {
	callee := tsx.Unreparse(call.Expression())
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text(), true
	}
	return "", false
}

// stepNameOrEmpty is `stepName(call) ?? ”`.
func stepNameOrEmpty(call *ast.Node) string {
	name, _ := stepName(call)
	return name
}

// declaringTypeName returns "" and false where the TS returns undefined.
func declaringTypeName(call *ast.Node, context *rule.Context) (name string, ok bool) {
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return "", false
	}
	symbol := context.Checker.GetSymbolAtLocation(callee.Name())
	if symbol == nil || len(symbol.Declarations) == 0 {
		return "", false
	}
	owner := tsx.Parent(symbol.Declarations[0])
	if owner != nil && (ast.IsClassDeclaration(owner) || ast.IsInterfaceDeclaration(owner)) && owner.Name() != nil {
		return owner.Name().Text(), true
	}
	return "", false
}

// leadingSqlText returns "" and false where the TS returns undefined; argument may be nil.
func leadingSqlText(argument *ast.Node) (text string, ok bool) {
	leading := skipOuterExpressions(argument)
	for leading != nil && ast.IsBinaryExpression(leading) && leading.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		leading = skipOuterExpressions(leading.AsBinaryExpression().Left)
	}
	if leading == nil {
		return "", false
	}
	if ast.IsTemplateExpression(leading) {
		return leading.AsTemplateExpression().Head.Text(), true
	}
	if ast.IsStringLiteralLike(leading) {
		return leading.Text(), true
	}
	// mysql2 also takes `{ sql, values }`.
	sql := propertyValue(leading, "sql")
	if sql != nil && ast.IsStringLiteralLike(sql) {
		return sql.Text(), true
	}
	return "", false
}

// `for (const statement of statements) conn.query(statement)`: the SQL text is the item itself, so
// there is no per-item value to fold into one statement.
func runsLoopItemAsSql(argument *ast.Node, context *rule.Context) bool {
	value := skipOuterExpressions(argument)
	if value == nil || !ast.IsIdentifier(value) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(value)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if !ast.IsVariableDeclaration(declaration) {
		return false
	}
	list := tsx.Parent(declaration)
	return ast.IsVariableDeclarationList(list) && ast.IsForOfStatement(tsx.Parent(list))
}

// Raw drivers carry no schema, so only loops over a collection count; `while` loops that page with a
// cursor stay quiet.
func iteratesCollection(node *ast.Node, context *rule.Context) bool {
	owner := collections.FindRepeatOwner(node, context.Checker)
	return owner != nil && IteratedCollection(owner) != nil
}

// A Sequelize `where` that already holds a list of keys (an array value or `[Op.in]`) covers a chunk.
func sequelizeWhereHasKeys(call *ast.Node, context *rule.Context) bool {
	for _, argument := range astkit.Arguments(call) {
		where := propertyValue(argument, "where")
		if where != nil && hasKeyList(where, true, context, 0) {
			return true
		}
	}
	return false
}

// A Mongoose `find`, `countDocuments` or `distinct` whose filter already names a `$in` list, even
// behind modifiers such as `lean()` or `exec()`.
func mongooseReadHasKeys(call *ast.Node, context *rule.Context) bool {
	var read *ast.Node
	for _, step := range chainCalls(call) {
		if mongooseListReads[stepNameOrEmpty(step)] {
			read = step
			break
		}
	}
	if read == nil {
		return false
	}
	var filter *ast.Node
	if stepNameOrEmpty(read) == "distinct" {
		filter = astkit.Argument(read, 1)
	} else {
		filter = astkit.Argument(read, 0)
	}
	return filter != nil && hasKeyList(filter, false, context, 0)
}

// sequelizeWrite returns nil where the TS returns undefined; so do the operation functions below.
func sequelizeWrite(call *ast.Node, name string, context *rule.Context) *libraryOperation {
	if !sequelizeWrites[name] {
		return nil
	}
	return &libraryOperation{executes: !sequelizeWhereHasKeys(call, context), write: true}
}

func batchedMongooseWrite(call *ast.Node, name string, context *rule.Context) bool {
	// `updateOne` and `deleteOne` change one document even with a `$in` filter; only `*Many` batches.
	first := astkit.Argument(call, 0)
	return strings.HasSuffix(name, "Many") && first != nil && hasKeyList(first, false, context, 0)
}

// chainedMongooseWriteResult is the object chainedMongooseWrite returns.
type chainedMongooseWriteResult struct {
	name      string
	writeCall *ast.Node
	executes  bool
}

// chainedMongooseWrite returns nil where the TS returns undefined.
func chainedMongooseWrite(call *ast.Node, context *rule.Context) *chainedMongooseWriteResult {
	for _, step := range chainCalls(call) {
		name, ok := stepName(step)
		if !ok || name == "" || !mongooseQueryWrites[name] {
			continue
		}
		callee := tsx.Unreparse(step.Expression())
		if !ast.IsPropertyAccessExpression(callee) {
			continue
		}
		owner := relcore.MethodOwner(callee.Name(), context.Checker)
		if owner != nil && *owner == "Mongoose Model" {
			return &chainedMongooseWriteResult{name: name, writeCall: step, executes: !batchedMongooseWrite(step, name, context)}
		}
	}
	return nil
}

func mongooseWrite(call *ast.Node, name string, owner string, context *rule.Context) *libraryOperation {
	if mongooseSaves[name] && (owner == "Mongoose Document" || (owner == "Mongoose Model" && name == "create")) {
		return &libraryOperation{executes: true, write: true, reason: saveMiddlewareReason}
	}
	if owner != "Mongoose Model" || !mongooseQueryWrites[name] {
		return nil
	}
	batched := batchedMongooseWrite(call, name, context)
	return &libraryOperation{executes: !batched && queryloopsquery.ConsumesLazyQuery(call, context.Checker), write: true}
}

func mikroOrmWrite(call *ast.Node, name string, context *rule.Context) *libraryOperation {
	if !mikroOrmWrites[name] {
		return nil
	}
	// `em.nativeUpdate(Entity, where, data)` and `repository.nativeUpdate(where, data)` (and
	// `nativeDelete`) read an array value as `$in`; a repository call starts with the filter object.
	first := astkit.Argument(call, 0)
	second := astkit.Argument(call, 1)
	filterFirst := first != nil && ast.IsObjectLiteralExpression(skipOuterExpressions(first))
	var where *ast.Node
	if name == "nativeUpdate" || name == "nativeDelete" {
		if filterFirst {
			where = first
		} else {
			where = second
		}
	}
	return &libraryOperation{executes: where == nil || !hasKeyList(where, true, context, 0), write: true}
}

func kyselyWrite(call *ast.Node, name string, context *rule.Context) *libraryOperation {
	if !kyselyExecutors[name] {
		return nil
	}
	typeName, _ := declaringTypeName(call, context)
	if !kyselyWriteBuilders[typeName] {
		return nil
	}
	batched := false
	for _, step := range chainCalls(call) {
		stepMethod := stepNameOrEmpty(step)
		if stepMethod == "values" {
			first := astkit.Argument(step, 0)
			if first != nil && isArrayType(first, context) {
				batched = true
				break
			}
			continue
		}
		operator := skipOuterExpressions(astkit.Argument(step, 1))
		third := astkit.Argument(step, 2)
		if stepMethod == "where" && operator != nil && ast.IsStringLiteralLike(operator) &&
			jskit.ToLowerCase(operator.Text()) == "in" && third != nil && isArrayType(third, context) {
			batched = true
			break
		}
	}
	return &libraryOperation{executes: !batched, write: true}
}

func objectionOperation(call *ast.Node, name string, context *rule.Context) *libraryOperation {
	if !objectionSteps[name] || !queryloopsquery.ConsumesLazyQuery(call, context.Checker) {
		return nil
	}
	steps := chainCalls(call)
	batched := false
	for _, step := range steps {
		stepMethod := stepNameOrEmpty(step)
		if !objectionBatchSteps[stepMethod] {
			continue
		}
		var keys *ast.Node
		if stepMethod == "whereIn" {
			keys = astkit.Argument(step, 1)
		} else {
			keys = astkit.Argument(step, 0)
		}
		if keys != nil && isArrayType(keys, context) {
			batched = true
			break
		}
	}
	write := false
	for _, step := range steps {
		if objectionWrites[stepNameOrEmpty(step)] {
			write = true
			break
		}
	}
	return &libraryOperation{executes: !batched, write: write}
}

func mysqlBindings(call *ast.Node, context *rule.Context) *ast.Node {
	values := skipOuterExpressions(astkit.Argument(call, 1))
	if configured := propertyValue(astkit.Argument(call, 0), "values"); configured != nil &&
		(values == nil || ast.IsArrowFunction(values) || ast.IsFunctionExpression(values)) {
		values = skipOuterExpressions(configured)
	}
	if values != nil && ast.IsIdentifier(values) {
		if initializer := perfanalysis.InitializerOf(values, context.Checker); initializer != nil && ast.IsArrayLiteralExpression(initializer) {
			return initializer
		}
	}
	return values
}

func mysqlBindsList(call *ast.Node, sql string, context *rule.Context) bool {
	placeholders := mysqlListPlaceholder.All(sql)
	if len(placeholders) == 0 {
		return false
	}
	values := mysqlBindings(call, context)
	if values == nil {
		return false
	}
	if !ast.IsArrayLiteralExpression(values) {
		// A typed array of arrays supplies a list at each placeholder.
		if !isArrayType(values, context) {
			return false
		}
		types := context.Checker.GetTypeArguments(context.Checker.GetTypeAtLocation(values))
		return len(types) == 1 && collections.IsArrayType(types[0], context.Checker)
	}
	// mysql2 consumes one value per ? or ??, including identifier placeholders.
	position, offset := 0, 0
	for _, placeholder := range placeholders {
		prefix := sql[offset:placeholder.Index]
		position += strings.Count(prefix, "?") - strings.Count(prefix, "??")
		if position >= len(values.Elements()) {
			break
		}
		binding := skipOuterExpressions(values.Elements()[position])
		boundType := context.Checker.GetTypeAtLocation(binding)
		if ast.IsArrayLiteralExpression(binding) || (boundType != nil && (checker.IsTupleType(boundType) || collections.IsArrayType(boundType, context.Checker))) {
			return true
		}
		offset = placeholder.Index
	}
	return false
}

func mysqlOperation(call *ast.Node, name string, context *rule.Context) *libraryOperation {
	if !mysqlMethods[name] {
		return nil
	}
	statement := astkit.Argument(call, 0)
	text, hasText := leadingSqlText(statement)
	if hasText && nonBatchableSql.Test(text) ||
		runsLoopItemAsSql(statement, context) ||
		!iteratesCollection(call, context) ||
		(hasText && name == "query" && mysqlBindsList(call, text, context)) {
		return &libraryOperation{executes: false, write: false}
	}
	return &libraryOperation{executes: true, write: hasText && writeSql.Test(text)}
}

// `find(filter).sort(order).toArray()` reads its filter from the cursor's `find()`, and
// `aggregate([{ $match: filter }, ...]).toArray()` from the leading `$match` stage. nil is undefined.
func cursorFilter(call *ast.Node) *ast.Node {
	steps := []*ast.Node{}
	for _, step := range chainCalls(call) {
		if step != call {
			steps = append(steps, step)
		}
	}
	for _, step := range steps {
		if stepNameOrEmpty(step) == "find" {
			return astkit.Argument(step, 0)
		}
	}
	var pipeline *ast.Node
	for _, step := range steps {
		if stepNameOrEmpty(step) == "aggregate" {
			pipeline = astkit.Argument(step, 0)
			break
		}
	}
	stages := skipOuterExpressions(pipeline)
	if stages == nil || !ast.IsArrayLiteralExpression(stages) || len(stages.Elements()) == 0 {
		return nil
	}
	return propertyValue(stages.Elements()[0], "$match")
}

func mongoDriverOperation(call *ast.Node, name string, context *rule.Context) *libraryOperation {
	write := mongoDriverWrites[name]
	if !write && !mongoDriverReads[name] {
		return nil
	}
	if !iteratesCollection(call, context) {
		return &libraryOperation{executes: false, write: write}
	}
	var filter *ast.Node
	switch name {
	case "toArray":
		filter = cursorFilter(call)
	case "distinct":
		filter = astkit.Argument(call, 1)
	default:
		filter = astkit.Argument(call, 0)
	}
	batched := (name == "toArray" || name == "distinct" || name == "countDocuments" || strings.HasSuffix(name, "Many")) && filter != nil
	return &libraryOperation{executes: !(batched && hasKeyList(filter, false, context, 0)), write: write}
}

// libraryLoopOperation is the per-item operation a loop call runs for the owners added beyond TypeORM, Knex and the
// ORM reads, or nil when the call is not one of them. owner is "" where the TS has undefined.
func libraryLoopOperation(call *ast.Node, owner string, name string, context *rule.Context) *libraryOperation {
	switch owner {
	case "Sequelize":
		return sequelizeWrite(call, name, context)
	case "Mongoose Model", "Mongoose Document":
		return mongooseWrite(call, name, owner, context)
	case "MikroORM":
		return mikroOrmWrite(call, name, context)
	case "Kysely":
		return kyselyWrite(call, name, context)
	case "Objection":
		return objectionOperation(call, name, context)
	case "mysql2":
		return mysqlOperation(call, name, context)
	case "MongoDB":
		return mongoDriverOperation(call, name, context)
	}
	return nil
}

// Tagged templates of these clients send the statement when awaited; builder tags such as Drizzle's
// `sql` do not.
var executingTagOwners = map[string]string{
	"postgres":                 "postgres.js",
	"@vercel/postgres":         "@vercel/postgres",
	"@neondatabase/serverless": "Neon",
}

// taggedLoopQueryResult is TaggedLoopQuery.
type taggedLoopQueryResult struct {
	owner string
	write bool
}

// An awaited `sql\`...\“ of postgres.js (or a client with the same tag API) that runs once per item
// of a collection. nil is undefined.
func taggedLoopQuery(node *ast.Node, context *rule.Context) *taggedLoopQueryResult {
	tagged := node.AsTaggedTemplateExpression()
	tag := tsx.Unreparse(tagged.Tag)
	template := tagged.Template
	if !ast.IsIdentifier(tag) && !ast.IsPropertyAccessExpression(tag) {
		return nil
	}
	var declarations []*ast.Node
	if typ := context.Checker.GetTypeAtLocation(tag); typ != nil && typ.Symbol() != nil {
		declarations = typ.Symbol().Declarations
	}
	owner := ""
	for _, declaration := range declarations {
		packageName, _ := perfanalysis.PackageOf(declaration)
		if found := executingTagOwners[packageName]; found != "" {
			owner = found
			break
		}
	}
	if owner == "" || !queryloopsquery.ConsumesLazyQuery(node, context.Checker) || !iteratesCollection(node, context) {
		return nil
	}
	// The literal parts together, so a `WITH` whose `UPDATE` follows an interpolation still reads as a write.
	var text string
	if ast.IsNoSubstitutionTemplateLiteral(template) {
		text = template.Text()
	} else {
		parts := []string{template.AsTemplateExpression().Head.Text()}
		for _, span := range template.AsTemplateExpression().TemplateSpans.Nodes {
			parts = append(parts, span.AsTemplateSpan().Literal.Text())
		}
		text = strings.Join(parts, " ")
	}
	if nonBatchableSql.Test(text) {
		return nil
	}
	// `= any(${ids})`, `in ${sql(ids)}` and `${sql(rows)}` already send every item in one statement; an
	// array for an array column, such as `values (${row.tags})`, does not.
	var spans []*ast.Node
	head := ""
	if ast.IsTemplateExpression(template) {
		spans = template.AsTemplateExpression().TemplateSpans.Nodes
		head = template.AsTemplateExpression().Head.Text()
	}
	batched := false
	for index, span := range spans {
		value := skipOuterExpressions(span.AsTemplateSpan().Expression)
		var helperArgument *ast.Node
		if owner == "postgres.js" && ast.IsCallExpression(value) &&
			context.NodeText(skipOuterExpressions(value.Expression())) == context.NodeText(tag) {
			helperArgument = astkit.Argument(value, 0)
		}
		if helperArgument != nil {
			if isArrayType(helperArgument, context) {
				batched = true
				break
			}
			continue
		}
		before := head
		if index != 0 {
			before = spans[index-1].AsTemplateSpan().Literal.Text()
		}
		if listOperand.Test(before) && isArrayType(value, context) {
			batched = true
			break
		}
	}
	if batched {
		return nil
	}
	return &taggedLoopQueryResult{owner: owner, write: writeSql.Test(text)}
}
