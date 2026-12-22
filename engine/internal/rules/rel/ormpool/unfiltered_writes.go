// Port of lib/performance/orm/unfiltered-writes.ts.
// orm-unfiltered-write: an UPDATE or DELETE with no filter rewrites or removes every row. Only a
// statement written in one expression is read: a builder kept in a variable may gain its filter
// later, so it stays quiet.
package ormpool

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/ormresolverslibrary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/ormresolverssql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// unfilteredWrite is UnfilteredWrite: what an unfiltered statement is reported as, the library, the operation
// ("update" or "delete") and what it changes ("row" or "document").
type unfilteredWrite struct {
	library   string
	operation string
	unit      string
}

// stepsAbove is StepsAbove: the method names chained on a call, read outwards up to the statement's outermost call.
type stepsAboveResult struct {
	steps []string
	outer *ast.Node
}

// stepsBelow is StepsBelow: the method names chained below a call, read inwards down to the call that starts the
// chain. base is nil where TypeScript has undefined.
type stepsBelowResult struct {
	steps []string
	base  *ast.Node
}

const unfilteredWriteRuleID = "orm-unfiltered-write"

var prismaWrites = map[string]string{
	"updateMany":          "update",
	"updateManyAndReturn": "update",
	"deleteMany":          "delete",
}
var mongoWrites = map[string]string{
	"updateMany": "update",
	"deleteMany": "delete",
}
var mikroOrmWrites = map[string]string{
	"nativeUpdate": "update",
	"nativeDelete": "delete",
}

// Mongoose query options that leave the filter unchanged; any other chained call, such as
// `.where()`, may add one.
var mongooseOptionSteps = map[string]bool{"session": true, "setOptions": true}
var promiseMethods = map[string]bool{"then": true, "catch": true, "finally": true}
var knexWrites = map[string]string{
	"update": "update",
	"del":    "delete",
	"delete": "delete",
}
var knexSteps = map[string]bool{"update": true, "del": true, "delete": true, "returning": true, "transacting": true, "timeout": true, "debug": true, "options": true}
var knexTableStarts = map[string]bool{"table": true, "from": true, "into": true}
var objectionWrites = map[string]string{
	"patch":  "update",
	"update": "update",
	"delete": "delete",
}
var objectionSteps = map[string]bool{
	"patch":       true,
	"update":      true,
	"delete":      true,
	"returning":   true,
	"context":     true,
	"transacting": true,
	"timeout":     true,
	"debug":       true,
}
var kyselyWrites = map[string]string{
	"updateTable": "update",
	"deleteFrom":  "delete",
}
var kyselyRunners = map[string]bool{"execute": true, "executeTakeFirst": true, "executeTakeFirstOrThrow": true}
var kyselySteps = map[string]bool{"set": true, "returning": true, "returningAll": true, "execute": true, "executeTakeFirst": true, "executeTakeFirstOrThrow": true}
var typeormWrites = map[string]string{
	"update":     "update",
	"delete":     "delete",
	"softDelete": "update",
}
var typeormSteps = map[string]bool{
	"update":         true,
	"delete":         true,
	"softDelete":     true,
	"set":            true,
	"from":           true,
	"returning":      true,
	"output":         true,
	"callListeners":  true,
	"updateEntity":   true,
	"useTransaction": true,
	"execute":        true,
}

var driverPackages = []string{
	"pg",
	"@types/pg",
	"pg-pool",
	"@types/pg-pool",
	"mysql2",
	"better-sqlite3",
	"@types/better-sqlite3",
}
var mysqlDriverPackages = []string{"mysql2"}
var driverRunners = map[string]bool{"query": true, "execute": true, "exec": true}
var sqlitePackages = []string{"better-sqlite3", "@types/better-sqlite3"}
var postgresJsPackages = []string{"postgres"}
var sqlDelete = jsre.MustCompile(`^delete\s+from\s+\S`, "i")

// SQLite `UPDATE OR IGNORE users SET ...` is still an UPDATE of every row.
var sqlUpdate = jsre.MustCompile(`^update\s+(?:or\s+(?:rollback|abort|replace|fail|ignore)\s+)?\S+(?:\s+(?:as\s+)?\w+)?\s+set\s`, "i")

// A top-level WHERE, or a LIMIT on a batched purge, keeps the statement quiet; one inside a
// subquery of SET filters only that subquery.
var sqlFilter = jsre.MustCompile(`\b(?:where|limit)\b`, "i")

// postgres.js values bound in SET are safe; any other interpolation may be the filter itself.
var postgresJsValueSlot = jsre.MustCompile(`(?:=|\bset)\s*$`, "i")
var sqlDollarQuote = jsre.MustCompile(`\$\w*\$`, "")
var sqlBackslashQuote = jsre.MustCompile(`\\['"]`, "")
var seedOrMigrationPath = jsre.MustCompile(`(?:\/(?:seeds?|seeders?|seeding|migrations?)\/)|(?:\/[^/]*(?:seed|migration)[^/]*\.[cm]?[jt]sx?$)`, "i")

func isEmptyObject(node *ast.Node) bool {
	if node == nil {
		return false
	}
	value := skipOuterExpressions(node)
	return ast.IsObjectLiteralExpression(value) && len(value.Properties()) == 0
}

// A literal `undefined`, which Prisma and the MongoDB delete calls read as no filter at all.
func isUndefinedLiteral(node *ast.Node, typeChecker *checker.Checker) bool {
	if node == nil {
		return false
	}
	return coresyntaxast.IsUnshadowedGlobal(skipOuterExpressions(node), "undefined", typeChecker)
}

// A property written as `name: value` or `name`, with a plain identifier or string name. The second result is false
// where TypeScript returns undefined.
func plainPropertyName(property *ast.Node) (string, bool) {
	if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
		return "", false
	}
	if ast.IsIdentifier(property.Name()) || ast.IsStringLiteral(property.Name()) {
		return property.Name().Text(), true
	}
	return "", false
}

// plainPropertyNamed is `plainPropertyName(property) === name`.
func plainPropertyNamed(property *ast.Node, name string) bool {
	text, ok := plainPropertyName(property)
	return ok && text == name
}

// Prisma options without `where`, or with `where: {}`. A spread, method or computed name may carry
// the filter. With `strictUndefinedChecks`, an explicit `undefined` filter is rejected before SQL runs.
func lacksPrismaWhere(options *ast.Node, typeChecker *checker.Checker, strictUndefined bool) bool {
	if options == nil || (!strictUndefined && isUndefinedLiteral(options, typeChecker)) {
		return true
	}
	value := skipOuterExpressions(options)
	if !ast.IsObjectLiteralExpression(value) {
		return false
	}
	properties := value.Properties()
	if slices.ContainsFunc(properties, func(property *ast.Node) bool {
		_, ok := plainPropertyName(property)
		return !ok
	}) {
		return false
	}
	whereIndex := slices.IndexFunc(properties, func(property *ast.Node) bool { return plainPropertyNamed(property, "where") })
	if whereIndex < 0 {
		return true
	}
	where := properties[whereIndex]
	return ast.IsPropertyAssignment(where) &&
		(isEmptyObject(where.Initializer()) || (!strictUndefined && isUndefinedLiteral(where.Initializer(), typeChecker)))
}

func stepsAbove(call *ast.Node) stepsAboveResult {
	var steps []string
	outer := call
	for {
		access := tsx.Parent(outer)
		if !ast.IsPropertyAccessExpression(access) || !isSlot(access.Expression(), outer) {
			break
		}
		outerCall := tsx.Parent(access)
		if !ast.IsCallExpression(outerCall) || !isSlot(outerCall.Expression(), access) {
			break
		}
		name := access.Name().Text()
		if promiseMethods[name] {
			break
		}
		steps = append(steps, name)
		outer = outerCall
	}
	return stepsAboveResult{steps: steps, outer: outer}
}

func stepsBelow(access *ast.Node) stepsBelowResult {
	var steps []string
	receiver := skipOuterExpressions(access.Expression())
	for ast.IsCallExpression(receiver) {
		callee := tsx.Unreparse(receiver.Expression())
		if !ast.IsPropertyAccessExpression(callee) || !ast.IsCallExpression(skipOuterExpressions(callee.Expression())) {
			return stepsBelowResult{steps: steps, base: receiver}
		}
		steps = append([]string{callee.Name().Text()}, steps...)
		receiver = skipOuterExpressions(callee.Expression())
	}
	return stepsBelowResult{steps: steps}
}

// Awaited, returned from an async function, handed to a promise combinator, or followed by `.then`.
func runsChain(outer *ast.Node, context *rule.Context) bool {
	next := tsx.Parent(outer)
	if ast.IsPropertyAccessExpression(next) &&
		isSlot(next.Expression(), outer) &&
		promiseMethods[next.Name().Text()] &&
		ast.IsCallExpression(tsx.Parent(next)) &&
		isSlot(tsx.Parent(next).Expression(), next) {
		return true
	}
	return queryloopsquery.ConsumesLazyQuery(outer, context.Checker)
}

// Awaited, returned, `.exec()`-ed or `.then`-ed, past option steps such as `.session()`.
func runsMongooseQuery(call *ast.Node, context *rule.Context) bool {
	outer := call
	for {
		next := tsx.Parent(outer)
		if !ast.IsPropertyAccessExpression(next) || !isSlot(next.Expression(), outer) {
			break
		}
		nextCall := tsx.Parent(next)
		if !ast.IsCallExpression(nextCall) || !isSlot(nextCall.Expression(), next) {
			return false
		}
		name := next.Name().Text()
		if name == "exec" || promiseMethods[name] {
			return true
		}
		if !mongooseOptionSteps[name] {
			return false
		}
		outer = nextCall
	}
	return queryloopsquery.ConsumesLazyQuery(outer, context.Checker)
}

// A generated delegate declaration, or a client from a verified `@prisma/client` import; the
// name-and-schema fallback alone is not evidence enough for this rule.
func isPrismaDelegateCall(access *ast.Node, context *rule.Context) bool {
	if !hasPrismaModelName(context, access.Name()) {
		return false
	}
	if symbol := context.Checker.GetSymbolAtLocation(access.Name()); symbol != nil && len(symbol.Declarations) > 0 {
		return true
	}
	delegate := skipOuterExpressions(access.Expression())
	return ast.IsPropertyAccessExpression(delegate) &&
		perfanalysis.PrismaClientReceiver(context.FS(), tsx.Unreparse(delegate.Expression()), context.Checker)
}

func prismaWrite(call *ast.Node, access *ast.Node, context *rule.Context) *unfilteredWrite {
	operation, ok := prismaWrites[access.Name().Text()]
	if !ok || !isPrismaDelegateCall(access, context) {
		return nil
	}
	strictUndefined := ormprisma.HasStrictUndefinedChecks(context.FS(), access, context.Checker)
	if !lacksPrismaWhere(astkit.Argument(call, 0), context.Checker, strictUndefined) {
		return nil
	}
	// `updateMany()` without data does not compile, so only `deleteMany()` may omit its options.
	if operation == "update" && (astkit.Argument(call, 0) == nil || isUndefinedLiteral(astkit.Argument(call, 0), context.Checker)) {
		return nil
	}
	return &unfilteredWrite{library: "Prisma", operation: operation, unit: "row"}
}

func mongoWrite(call *ast.Node, access *ast.Node, context *rule.Context) *unfilteredWrite {
	operation, ok := mongoWrites[access.Name().Text()]
	if !ok {
		return nil
	}
	// `deleteMany(undefined)` deletes everything; `updateMany(undefined, ...)` is rejected by the driver.
	filter := astkit.Argument(call, 0)
	noFilter := filter == nil || isUndefinedLiteral(filter, context.Checker)
	if noFilter {
		if operation == "update" {
			return nil
		}
	} else if !isEmptyObject(filter) {
		return nil
	}
	if perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"mongodb"}) {
		return &unfilteredWrite{library: "MongoDB", operation: operation, unit: "document"}
	}
	// A Mongoose query is lazy and mutable: one built from another query, kept in a variable or
	// followed by `.where()` may still be filtered, so only a directly executed query counts.
	if ast.IsCallExpression(skipOuterExpressions(access.Expression())) {
		return nil
	}
	if !runsMongooseQuery(call, context) {
		return nil
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"mongoose"}) {
		return nil
	}
	return &unfilteredWrite{library: "Mongoose", operation: operation, unit: "document"}
}

// `em.nativeDelete(Entity, {})` takes the filter second; `repository.nativeDelete({})` first.
func mikroOrmWrite(call *ast.Node, access *ast.Node, context *rule.Context) *unfilteredWrite {
	operation, ok := mikroOrmWrites[access.Name().Text()]
	if !ok || !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, ormresolverslibrary.MIKRO_ORM_PACKAGES) {
		return nil
	}
	var owner *ast.Node
	if symbol := context.Checker.GetSymbolAtLocation(access.Name()); symbol != nil && len(symbol.Declarations) > 0 {
		owner = symbol.Declarations[0].Parent
	}
	ownerName := ""
	if owner != nil && (ast.IsClassLike(owner) || ast.IsInterfaceDeclaration(owner)) && owner.Name() != nil {
		ownerName = owner.Name().Text()
	}
	if ownerName == "" {
		return nil
	}
	filterIndex := 1
	if strings.Contains(ownerName, "Repository") {
		filterIndex = 0
	}
	if !isEmptyObject(astkit.Argument(call, filterIndex)) {
		return nil
	}
	return &unfilteredWrite{library: "MikroORM", operation: operation, unit: "row"}
}

// everyStep is `[...below.steps, ...above.steps].every((step) => allowed.has(step))`.
func everyStep(below []string, above []string, allowed map[string]bool) bool {
	for _, steps := range [][]string{below, above} {
		for _, step := range steps {
			if !allowed[step] {
				return false
			}
		}
	}
	return true
}

func knexWrite(call *ast.Node, access *ast.Node, context *rule.Context) *unfilteredWrite {
	operation, ok := knexWrites[access.Name().Text()]
	if !ok {
		return nil
	}
	below := stepsBelow(access)
	above := stepsAbove(call)
	if below.base == nil {
		return nil
	}
	base := tsx.Unreparse(below.base.Expression())
	if base == nil || len(tsx.Arguments(below.base)) == 0 {
		return nil
	}
	if !everyStep(below.steps, above.steps, knexSteps) {
		return nil
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"knex"}) {
		return nil
	}
	// `knex('users')`, `this.knex('users')` or `db.table('users')` on a Knex instance. A project
	// factory such as `scoped('users')` may already filter, and `knex.where(...)` does.
	connection := base
	if ast.IsPropertyAccessExpression(base) && knexTableStarts[base.Name().Text()] {
		connection = tsx.Unreparse(base.Expression())
	}
	if !isPackageType(context, connection, []string{"knex"}, relcore.KnexDatabaseTypes) {
		return nil
	}
	if !runsChain(above.outer, context) {
		return nil
	}
	return &unfilteredWrite{library: "Knex", operation: operation, unit: "row"}
}

// Only the static `Model.query()`: `$query()` and `$relatedQuery()` are already scoped to rows.
func objectionWrite(call *ast.Node, access *ast.Node, context *rule.Context) *unfilteredWrite {
	operation, ok := objectionWrites[access.Name().Text()]
	if !ok {
		return nil
	}
	below := stepsBelow(access)
	above := stepsAbove(call)
	if below.base == nil {
		return nil
	}
	base := tsx.Unreparse(below.base.Expression())
	if base == nil || !ast.IsPropertyAccessExpression(base) || base.Name().Text() != "query" {
		return nil
	}
	if !everyStep(below.steps, above.steps, objectionSteps) {
		return nil
	}
	// A model that overrides `query()` may add a default scope.
	if !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"objection"}) {
		return nil
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), base, context.Checker, []string{"objection"}) {
		return nil
	}
	if !runsChain(above.outer, context) {
		return nil
	}
	return &unfilteredWrite{library: "Objection", operation: operation, unit: "row"}
}

func kyselyWrite(call *ast.Node, access *ast.Node, context *rule.Context) *unfilteredWrite {
	operation, ok := kyselyWrites[access.Name().Text()]
	if !ok {
		return nil
	}
	steps := stepsAbove(call).steps
	last := ""
	if len(steps) > 0 {
		last = steps[len(steps)-1]
	}
	if !kyselyRunners[last] || !everyStep(steps, nil, kyselySteps) {
		return nil
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"kysely"}) {
		return nil
	}
	return &unfilteredWrite{library: "Kysely", operation: operation, unit: "row"}
}

func typeormWrite(call *ast.Node, access *ast.Node, context *rule.Context) *unfilteredWrite {
	operation, ok := typeormWrites[access.Name().Text()]
	if !ok {
		return nil
	}
	below := stepsBelow(access)
	above := stepsAbove(call)
	if below.base == nil {
		return nil
	}
	base := tsx.Unreparse(below.base.Expression())
	if base == nil || !ast.IsPropertyAccessExpression(base) || base.Name().Text() != "createQueryBuilder" {
		return nil
	}
	if len(above.steps) == 0 || above.steps[len(above.steps)-1] != "execute" {
		return nil
	}
	if !everyStep(below.steps, above.steps, typeormSteps) {
		return nil
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"typeorm"}) {
		return nil
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), base, context.Checker, []string{"typeorm"}) {
		return nil
	}
	return &unfilteredWrite{library: "TypeORM query builder", operation: operation, unit: "row"}
}

// Every statement of a literal script; a statement that is not a plain DELETE or UPDATE is skipped. "" is the
// TypeScript undefined.
func unfilteredSqlOperation(text string, mysql bool) string {
	// A backslash before a quote is an escape in MySQL but not in standard SQL, so string bounds are unsure.
	if sqlDollarQuote.Test(text) || sqlBackslashQuote.Test(text) {
		return ""
	}
	for statement := range strings.SplitSeq(requestsql.StripSqlCommentsAndLiterals(text, mysql, false, mysql), ";") {
		trimmed, ok := ormresolverssql.MainStatement(statement, false)
		if !ok || sqlFilter.Test(trimmed) {
			continue
		}
		if sqlDelete.Test(trimmed) {
			return "delete"
		}
		if sqlUpdate.Test(trimmed) {
			return "update"
		}
	}
	return ""
}

// literalText returns false where TypeScript returns undefined.
func literalText(node *ast.Node) (string, bool) {
	if node == nil {
		return "", false
	}
	value := skipOuterExpressions(node)
	if ast.IsStringLiteral(value) || ast.IsNoSubstitutionTemplateLiteral(value) {
		return value.Text(), true
	}
	return "", false
}

// pg's query config `{ text: 'DELETE FROM t', values }`; a spread or computed name may replace the text.
func queryConfigText(node *ast.Node, typeChecker *checker.Checker) (string, bool) {
	var value *ast.Node
	if node != nil {
		value = skipOuterExpressions(node)
	}
	if value == nil || !ast.IsObjectLiteralExpression(value) {
		return "", false
	}
	properties := value.Properties()
	if slices.ContainsFunc(properties, func(property *ast.Node) bool {
		_, ok := plainPropertyName(property)
		return !ok
	}) {
		return "", false
	}
	textIndex := slices.IndexFunc(properties, func(property *ast.Node) bool { return plainPropertyNamed(property, "text") })
	if textIndex < 0 {
		return "", false
	}
	text := properties[textIndex]
	if ast.IsPropertyAssignment(text) {
		return literalText(text.Initializer())
	}
	if !ast.IsShorthandPropertyAssignment(text) {
		return "", false
	}
	symbol := typeChecker.GetShorthandAssignmentValueSymbol(text)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		!coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return "", false
	}
	return literalText(declaration.Initializer())
}

func driverWrite(call *ast.Node, access *ast.Node, context *rule.Context) *unfilteredWrite {
	method := access.Name().Text()
	var text string
	var hasText bool
	if driverRunners[method] {
		text, hasText = literalText(astkit.Argument(call, 0))
		if !hasText && method == "query" {
			text, hasText = queryConfigText(astkit.Argument(call, 0), context.Checker)
		}
		if !hasText || !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, driverPackages) {
			return nil
		}
	} else if method == "run" {
		// better-sqlite3: `db.prepare('DELETE FROM t').run()`, or `.run(values)` for SET placeholders.
		prepared := skipOuterExpressions(access.Expression())
		if !ast.IsCallExpression(prepared) || !ast.IsPropertyAccessExpression(tsx.Unreparse(prepared.Expression())) {
			return nil
		}
		preparedCallee := tsx.Unreparse(prepared.Expression())
		if preparedCallee.Name().Text() != "prepare" {
			return nil
		}
		text, hasText = literalText(astkit.Argument(prepared, 0))
		if !hasText || !perfanalysis.DeclaredInPackage(context.FS(), preparedCallee, context.Checker, sqlitePackages) {
			return nil
		}
	} else {
		return nil
	}
	operation := unfilteredSqlOperation(text, perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, mysqlDriverPackages))
	if operation != "" {
		return &unfilteredWrite{library: "SQL", operation: operation, unit: "row"}
	}
	return nil
}

func copiesColumnDuringSchemaChange(call *ast.Node) bool {
	update := tsx.Unreparse(call.Expression())
	reference := astkit.Argument(call, 1)
	if !ast.IsPropertyAccessExpression(update) ||
		!ast.IsCallExpression(tsx.Unreparse(update.Expression())) ||
		reference == nil ||
		!ast.IsCallExpression(reference) ||
		!ast.IsPropertyAccessExpression(tsx.Unreparse(reference.Expression())) ||
		tsx.Unreparse(reference.Expression()).Name().Text() != "ref" {
		return false
	}
	updateTarget := tsx.Unreparse(update.Expression())
	table := astkit.Argument(updateTarget, 0)
	database := nodeText(tsx.Unreparse(updateTarget.Expression()))
	if table == nil || nodeText(tsx.Unreparse(tsx.Unreparse(reference.Expression()).Expression())) != database {
		return false
	}
	statement := tsx.FindAncestor(call, ast.IsExpressionStatement)
	if statement == nil || !ast.IsBlock(tsx.Parent(statement)) {
		return false
	}
	siblings := tsx.Statements(tsx.Parent(statement))
	index := slices.Index(siblings, statement)
	for _, offset := range []int{-1, 1} {
		if index+offset < 0 || index+offset >= len(siblings) {
			return false
		}
		step := siblings[index+offset]
		if !ast.IsExpressionStatement(step) || !ast.IsAwaitExpression(tsx.Unreparse(step.Expression())) {
			return false
		}
		change := tsx.Unreparse(tsx.Unreparse(step.Expression()).Expression())
		if !ast.IsCallExpression(change) ||
			nodeText(tsx.Unreparse(change.Expression())) != database+".schema.alterTable" ||
			astkit.Argument(change, 0) == nil ||
			nodeText(astkit.Argument(change, 0)) != nodeText(table) {
			return false
		}
	}
	return true
}

func dropsOwnCollections(node *ast.Node, typeChecker *checker.Checker) bool {
	access := tsx.Parent(node)
	if !ast.IsPropertyAccessExpression(access) {
		return false
	}
	collection := tsx.Unreparse(access.Expression())
	if ast.IsIdentifier(collection) {
		collection = perfanalysis.InitializerOf(collection, typeChecker)
	}
	if collection == nil ||
		!ast.IsCallExpression(collection) ||
		!ast.IsPropertyAccessExpression(tsx.Unreparse(collection.Expression())) ||
		tsx.Unreparse(tsx.Unreparse(collection.Expression()).Expression()).Kind != ast.KindThisKeyword ||
		tsx.Unreparse(collection.Expression()).Name().Text() != "collection" {
		return false
	}
	callback := tsx.FindAncestor(node, ast.IsFunctionLike)
	if callback == nil || !ast.IsArrowFunction(callback) || !ast.IsCallExpression(tsx.Parent(callback)) {
		return false
	}
	callbackCall := tsx.Parent(callback)
	mapAccess := tsx.Unreparse(callbackCall.Expression())
	name := astkit.Argument(collection, 0)
	var parameter *ast.Node
	if parameters := tsx.Parameters(callback); len(parameters) > 0 {
		parameter = parameters[0]
	}
	if !ast.IsPropertyAccessExpression(mapAccess) ||
		mapAccess.Name().Text() != "map" ||
		!ast.IsIdentifier(tsx.Unreparse(mapAccess.Expression())) ||
		name == nil ||
		!ast.IsPropertyAccessExpression(name) ||
		name.Name().Text() != "name" ||
		parameter == nil {
		return false
	}
	nameSymbol := typeChecker.GetSymbolAtLocation(tsx.Unreparse(name.Expression()))
	if nameSymbol == nil || !slices.Contains(nameSymbol.Declarations, parameter) {
		return false
	}
	list := perfanalysis.InitializerOf(tsx.Unreparse(mapAccess.Expression()), typeChecker)
	if list == nil || !ast.IsAwaitExpression(list) || nodeText(tsx.Unreparse(list.Expression())) != "this.listCollections().toArray()" {
		return false
	}
	owner := tsx.FindAncestor(callbackCall, ast.IsFunctionLike)
	if owner == nil || !ast.IsFunctionExpression(owner) || tsx.FindAncestor(list, ast.IsFunctionLike) != owner {
		return false
	}
	assignment := tsx.Parent(owner)
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	left := tsx.Unreparse(assignment.AsBinaryExpression().Left)
	return ast.IsPropertyAccessExpression(left) && left.Name().Text() == "dropDatabase"
}

// writeContext returns "" where TypeScript returns undefined.
func writeContext(node *ast.Node, write *unfilteredWrite, typeChecker *checker.Checker) string {
	if write.library == "Knex" &&
		write.operation == "update" &&
		ast.IsCallExpression(tsx.Parent(tsx.Parent(node))) &&
		copiesColumnDuringSchemaChange(tsx.Parent(tsx.Parent(node))) {
		return "A column copy between schema changes on this table may need to include every row."
	}
	if write.library == "MongoDB" && write.operation == "delete" && dropsOwnCollections(node, typeChecker) {
		return "This database removal implementation may intentionally erase every document. Verify the target database."
	}
	if seedOrMigrationPath.Test(system.NormalizeSlashes(ast.GetSourceFileOfNode(node).FileName())) {
		return "Write in a seed or migration source. Verify the table is meant to be cleared or rewritten."
	}
	return ""
}

func reportUnfilteredWrite(node *ast.Node, write *unfilteredWrite, context *rule.Context) {
	effect := "rewrites"
	if write.operation == "delete" {
		effect = "deletes"
	}
	scope := "collection"
	if write.unit == "row" {
		scope = "table"
	}
	context.Report(
		node,
		unfilteredWriteRuleID,
		"This "+write.library+" "+write.operation+" has no filter, so it "+effect+" every "+write.unit+" in the "+scope+". Add the missing filter; if the whole "+scope+" is meant to change, mark the line as reviewed.",
		writeContext(node, write, context.Checker),
		nil,
	)
}

// UnfilteredWritesCheck is `check` of unfiltered-writes.ts.
func UnfilteredWritesCheck(call *ast.Node, context *rule.Context) {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) {
		return
	}
	write := prismaWrite(call, access, context)
	if write == nil {
		write = mongoWrite(call, access, context)
	}
	if write == nil {
		write = mikroOrmWrite(call, access, context)
	}
	if write == nil {
		write = knexWrite(call, access, context)
	}
	if write == nil {
		write = objectionWrite(call, access, context)
	}
	if write == nil {
		write = kyselyWrite(call, access, context)
	}
	if write == nil {
		write = typeormWrite(call, access, context)
	}
	if write == nil {
		write = driverWrite(call, access, context)
	}
	if write != nil {
		reportUnfilteredWrite(access.Name(), write, context)
	}
}

func isPostgresTemplate(node *ast.Node, context *rule.Context) bool {
	return ast.IsTaggedTemplateExpression(node) &&
		isPackageType(context, tsx.Unreparse(node.AsTaggedTemplateExpression().Tag), postgresJsPackages, nil)
}

// A nested sql`...` fragment, written inline, held in a variable or typed as a postgres.js query, is
// inlined into the statement, so it may carry the WHERE. Another tag, such as `String.raw`, only
// builds a string, which postgres.js binds as a value.
func isPostgresFragment(expression *ast.Node, context *rule.Context) bool {
	value := skipOuterExpressions(expression)
	if isPostgresTemplate(value, context) {
		return true
	}
	if ast.IsIdentifier(value) {
		symbol := context.Checker.GetSymbolAtLocation(value)
		var declaration *ast.Node
		if symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		var initializer *ast.Node
		if declaration != nil && ast.IsVariableDeclaration(declaration) {
			initializer = declaration.Initializer()
		}
		if initializer != nil && isPostgresTemplate(skipOuterExpressions(initializer), context) {
			return true
		}
	}
	return isPackageType(context, value, postgresJsPackages, nil)
}

// postgres.js: sql`DELETE FROM sessions`, executed when awaited.
func CheckTemplate(node *ast.Node, context *rule.Context) {
	tagged := node.AsTaggedTemplateExpression()
	template := tagged.Template
	var text string
	if ast.IsNoSubstitutionTemplateLiteral(template) {
		text = template.Text()
	} else {
		templateExpression := template.AsTemplateExpression()
		text = templateExpression.Head.Text()
		for _, span := range templateExpression.TemplateSpans.Nodes {
			if !postgresJsValueSlot.Test(text) || isPostgresFragment(span.Expression(), context) {
				return
			}
			text += "$1" + span.AsTemplateSpan().Literal.Text()
		}
	}
	// A stored or nested fragment runs only inside another statement, which may filter it.
	if !runsChain(node, context) {
		return
	}
	operation := unfilteredSqlOperation(text, false)
	tag := tsx.Unreparse(tagged.Tag)
	if operation == "" || !isPackageType(context, tag, postgresJsPackages, nil) {
		return
	}
	reportUnfilteredWrite(tag, &unfilteredWrite{library: "SQL", operation: operation, unit: "row"}, context)
}
