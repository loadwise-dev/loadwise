// Port of lib/performance/orm/find-then-create.ts.

package ormdrizzle

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormprisma"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/queryloopsquery"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/schema"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/schemadrizzle"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// uniquenessVerdict is the TS `UniquenessVerdict`; reason is "" where TypeScript has undefined.
type uniquenessVerdict struct {
	enforced bool
	reason   string
}

// typeormSite is the object typeormTarget returns: the library, the entity and the arguments after it, its table and
// the model key.
type typeormSite struct {
	entity *ast.Node
	args   []*ast.Node
	table  *model.SchemaTable
	model  string
}

// prismaSite is the object prismaTarget returns.
type prismaSite struct {
	table *model.SchemaTable
	model string
}

// triState is a TypeScript `boolean | undefined`.
type triState int

const (
	triUnknown triState = iota
	triFalse
	triTrue
)

// findThenCreateIsMethodCall is isMethodCall of find-then-create.ts (isMethodCall of find-then-create-models.ts is the
// same test).
func findThenCreateIsMethodCall(call *ast.Node) bool {
	return ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression()))
}

const findThenCreateRuleID = "find-then-create-race"

var prismaLookups = map[string]bool{"findFirst": true, "findUnique": true}
var typeormLookups = map[string]bool{"findOne": true, "findOneBy": true}
var typeormCreates = map[string]bool{"save": true, "insert": true}

// Text that shows the function already serializes the check or handles the duplicate: a serializable transaction, a row
// or advisory lock, a Redis WATCH, or code that catches the unique violation (Prisma P2002, Postgres 23505, MySQL 1062,
// MongoDB 11000, Sequelize UniqueConstraintError, MikroORM UniqueConstraintViolationException).
var protectionPattern = jsre.MustCompile(
	`serializable|for\s+(?:update|share)|pessimistic_|pg_advisory|forUpdate|\bP2002\b|\b23505\b|ER_DUP_ENTRY|\bE?11000\b|duplicate key|unique\s*constraint|\.watch\(`,
	"i")

// A lookup's table comes from an entity or schema file, which can change while the function's file does not.
var lookupsByChecker = rule.NewKey[map[*ast.Node][]*lookupSite]("R-rel-orm-drizzle.lookupsByChecker")

const mongodbReason = "The MongoDB driver creates indexes at runtime (`createIndex`), so whether this key already has a unique index is unknown here."

// fixAdvice is the fix each library offers besides a unique constraint the insert can fail on.
func fixAdvice(library findCreateLibrary, key string) string {
	switch library {
	case libraryPrisma, libraryTypeorm:
		return sqlAdvice(key)
	case librarySequelize:
		return "Add a unique constraint on " + key + " and let the insert fail (catch `UniqueConstraintError`), or use `findOrCreate` / `upsert` backed by that constraint. "
	case libraryMongoose, libraryMongodb:
		return mongoAdvice(key)
	case libraryMikroOrm:
		return "Add a unique constraint on " + key + " and let the insert fail (catch `UniqueConstraintViolationException`) or use `em.upsert`. "
	case libraryKnex, libraryObjection:
		return builderAdvice(key)
	default:
		return "Add a unique constraint on " + key + " and use `.onConflict((oc) => oc.columns([...]).doNothing())` (MySQL: `.ignore()`), or let the insert fail and catch Postgres 23505 or MySQL ER_DUP_ENTRY. "
	}
}

func sqlAdvice(key string) string {
	return "Add a unique constraint on " + key + " and let the insert fail (catch Prisma P2002 or Postgres 23505) or use `upsert` / `INSERT ... ON CONFLICT DO NOTHING`. "
}

func mongoAdvice(key string) string {
	return "Add a unique index on " + key + " and let the insert fail (catch duplicate key error 11000), or write it as one `findOneAndUpdate(filter, { $setOnInsert: doc }, { upsert: true })` backed by that index. "
}

func builderAdvice(key string) string {
	return "Add a unique constraint on " + key + " and use `.onConflict([...]).ignore()` or `.merge()`, or let the insert fail and catch Postgres 23505 or MySQL ER_DUP_ENTRY. "
}

// typeormTarget is the entity and the arguments after it, for a Repository call or an EntityManager call that names the
// entity first; nil where TypeScript returns undefined.
func typeormTarget(call *ast.Node, context *rule.Context) *typeormSite {
	access := tsx.Unreparse(call.Expression())
	if !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"typeorm"}) {
		return nil
	}
	ownerName := ""
	if symbol := perfanalysis.ResolvedSymbol(access, context.Checker); symbol != nil && len(symbol.Declarations) > 0 {
		owner := tsx.Parent(symbol.Declarations[0])
		if owner != nil && ast.IsClassDeclaration(owner) && owner.Name() != nil {
			ownerName = owner.Name().Text()
		}
	}
	if ownerName == "BaseEntity" {
		return nil
	}
	args := append([]*ast.Node{}, tsx.Arguments(call)...)
	var entity *ast.Node
	if ownerName == "EntityManager" {
		if len(args) > 0 {
			entity = args[0]
			args = args[1:]
		}
	} else {
		entity = schemadrizzle.RepositoryEntity(access.Expression(), context.Checker)
	}
	if entity == nil {
		return nil
	}
	table := schemadrizzle.TypeormTableOf(entity, context.Checker)
	return &typeormSite{entity: entity, args: args, table: table, model: "typeorm:" + tableNameOrText(table, entity)}
}

func prismaTarget(call *ast.Node, context *rule.Context) *prismaSite {
	access := tsx.Unreparse(call.Expression())
	modelName, _ := ormprisma.PrismaModelName(context.FS(), access.Name(), context.Checker)
	if modelName == "" {
		return nil
	}
	return &prismaSite{table: ormprisma.PrismaTableFor(context.FS(), access, context.Checker, nil), model: "prisma:" + modelName}
}

func lookupOf(call *ast.Node, context *rule.Context) *lookupSite {
	if lookup := ormLookupOf(call, context); lookup != nil {
		return lookup
	}
	if lookup := modelLookupOf(call, context); lookup != nil {
		return lookup
	}
	if lookup := builderLookupOf(call, context); lookup != nil {
		return lookup
	}
	return redisLookupOf(call, context)
}

func ormLookupOf(call *ast.Node, context *rule.Context) *lookupSite {
	if !findThenCreateIsMethodCall(call) {
		return nil
	}
	method := tsx.Unreparse(call.Expression()).Name().Text()
	if prismaLookups[method] {
		target := prismaTarget(call, context)
		if target == nil {
			return nil
		}
		fields := whereFields(optionProperty(firstArgument(call), "where"), context)
		if fields == nil {
			return nil
		}
		return &lookupSite{library: libraryPrisma, model: target.model, table: target.table, call: call, method: method, fields: fields}
	}
	if !typeormLookups[method] {
		return nil
	}
	target := typeormTarget(call, context)
	if target == nil {
		return nil
	}
	var first *ast.Node
	if len(target.args) > 0 {
		first = target.args[0]
	}
	if method == "findOne" && optionProperty(first, "lock") != nil {
		return nil
	}
	var where *ast.Node
	if method == "findOneBy" {
		where = skipOuterExpressions(first)
	} else {
		where = optionProperty(first, "where")
	}
	fields := whereFields(where, context)
	if fields == nil {
		return nil
	}
	return &lookupSite{library: libraryTypeorm, model: target.model, table: target.table, call: call, method: method, fields: fields}
}

// entityLiteral: `repo.create({...})` builds the entity in memory, so `save(repo.create({...}))` writes what the
// literal holds.
func entityLiteral(argument *ast.Node) *ast.Node {
	value := skipOuterExpressions(argument)
	if value != nil && ast.IsCallExpression(value) {
		callee := tsx.Unreparse(value.Expression())
		if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "create" {
			return skipOuterExpressions(firstArgument(value))
		}
	}
	return value
}

func creationOf(call *ast.Node, context *rule.Context) *creationSite {
	if creation := ormCreationOf(call, context); creation != nil {
		return creation
	}
	if creation := modelCreationOf(call, context); creation != nil {
		return creation
	}
	if creation := builderCreationOf(call, context); creation != nil {
		return creation
	}
	return redisCreationOf(call, context)
}

func ormCreationOf(call *ast.Node, context *rule.Context) *creationSite {
	if !findThenCreateIsMethodCall(call) {
		return nil
	}
	access := tsx.Unreparse(call.Expression())
	method := access.Name().Text()
	if method == "create" {
		target := prismaTarget(call, context)
		if target != nil {
			if fields := objectFields(optionProperty(firstArgument(call), "data"), plainValue); fields != nil {
				return &creationSite{library: libraryPrisma, model: target.model, table: target.table, node: access.Name(), method: method, fields: fields}
			}
		}
	}
	if !typeormCreates[method] {
		return nil
	}
	target := typeormTarget(call, context)
	if target == nil {
		return nil
	}
	var first *ast.Node
	if len(target.args) > 0 {
		first = target.args[0]
	}
	fields := objectFields(entityLiteral(first), plainValue)
	if fields == nil {
		return nil
	}
	return &creationSite{library: libraryTypeorm, model: target.model, table: target.table, node: access.Name(), method: method, fields: fields}
}

func lookupsIn(owner *ast.Node, context *rule.Context) []*lookupSite {
	lookupsByFunction := lookupsByChecker.InProgram(context.Program, func() map[*ast.Node][]*lookupSite {
		return map[*ast.Node][]*lookupSite{}
	})
	if known, ok := lookupsByFunction[owner]; ok {
		return known
	}
	lookups := []*lookupSite{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node != owner && ast.IsFunctionLike(node) {
			return
		}
		if ast.IsCallExpression(node) {
			if lookup := lookupOf(node, context); lookup != nil {
				lookups = append(lookups, lookup)
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(owner.Body())
	lookupsByFunction[owner] = lookups
	return lookups
}

func boundNames(call *ast.Node) map[string]bool {
	awaited := queryloopsquery.AwaitedResult(call)
	if awaited == nil {
		awaited = call
	}
	parent := tsx.Parent(sharedmisc.OutermostExpression(awaited))
	if ast.IsVariableDeclaration(parent) && ast.IsIdentifier(parent.Name()) {
		return map[string]bool{parent.Name().Text(): true}
	}
	return map[string]bool{}
}

func mentions(root *ast.Node, names map[string]bool, call *ast.Node) bool {
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if node == call || (ast.IsIdentifier(node) && names[node.Text()]) {
			found = true
		} else {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(root)
	return found
}

func exitsEarly(statement *ast.Node) bool {
	last := statement
	if ast.IsBlock(statement) {
		statements := tsx.Statements(statement)
		if len(statements) == 0 {
			return false
		}
		last = statements[len(statements)-1]
	}
	return ast.IsReturnStatement(last) || ast.IsThrowStatement(last)
}

func isNothing(expression *ast.Node) bool {
	return expression.Kind == ast.KindNullKeyword ||
		(ast.IsIdentifier(expression) && expression.Text() == "undefined") ||
		(ast.IsNumericLiteral(expression) && expression.Text() == "0")
}

func triOf(value bool) triState {
	if value {
		return triTrue
	}
	return triFalse
}

// valueOnMiss is the value a condition has when the lookup found nothing: `found` and `await lookup()` are false,
// `!found` and `found === null` are true, `&&` / `||` combine their sides, and anything else is unknown (undefined).
func valueOnMiss(condition *ast.Node, names map[string]bool, call *ast.Node) triState {
	expression := skipOuterExpressions(condition)
	if expression == call || (ast.IsIdentifier(expression) && names[expression.Text()]) {
		return triFalse
	}
	if ast.IsAwaitExpression(expression) {
		return valueOnMiss(expression.Expression(), names, call)
	}
	if ast.IsPrefixUnaryExpression(expression) && expression.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		inner := valueOnMiss(expression.AsPrefixUnaryExpression().Operand, names, call)
		switch inner {
		case triUnknown:
			return triUnknown
		case triTrue:
			return triFalse
		default:
			return triTrue
		}
	}
	if !ast.IsBinaryExpression(expression) {
		return triUnknown
	}
	binary := expression.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	if operator == ast.KindAmpersandAmpersandToken || operator == ast.KindBarBarToken {
		sides := [2]triState{valueOnMiss(binary.Left, names, call), valueOnMiss(binary.Right, names, call)}
		// A false side settles `&&` and a true side settles `||`.
		decisive := triOf(operator == ast.KindBarBarToken)
		if sides[0] == decisive || sides[1] == decisive {
			return decisive
		}
		opposite := triOf(operator != ast.KindBarBarToken)
		if sides[0] == opposite && sides[1] == opposite {
			return opposite
		}
		return triUnknown
	}
	isEquality := operator == ast.KindEqualsEqualsEqualsToken || operator == ast.KindEqualsEqualsToken
	isInequality := operator == ast.KindExclamationEqualsEqualsToken || operator == ast.KindExclamationEqualsToken
	left, right := skipOuterExpressions(binary.Left), skipOuterExpressions(binary.Right)
	var tested *ast.Node
	if isNothing(right) {
		tested = left
	} else if isNothing(left) {
		tested = right
	}
	if tested == nil || valueOnMiss(tested, names, call) != triFalse || !(isEquality || isInequality) {
		return triUnknown
	}
	return triOf(isEquality)
}

// dependsOnLookup: the creation runs when the lookup found nothing: it sits in the branch of an `if` on the result that a
// miss takes, or follows an `if` that returns or throws but is false on a miss.
func dependsOnLookup(lookup *lookupSite, creation *creationSite, owner *ast.Node) bool {
	names := boundNames(lookup.call)
	within := func(node *ast.Node) bool {
		return node != nil && node.Pos() <= creation.node.Pos() && creation.node.End() <= node.End()
	}
	gated := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if gated || (node != owner && ast.IsFunctionLike(node)) {
			return
		}
		if ast.IsIfStatement(node) && mentions(node.Expression(), names, lookup.call) {
			ifStatement := node.AsIfStatement()
			// An unknown value proves nothing, so the creation must be reached whenever the lookup misses.
			onMiss := valueOnMiss(node.Expression(), names, lookup.call)
			whenTrue := within(ifStatement.ThenStatement) && onMiss == triTrue
			whenFalse := within(ifStatement.ElseStatement) && onMiss == triFalse
			guardsRest := ifStatement.ElseStatement == nil &&
				within(tsx.Parent(node)) &&
				node.End() <= creation.node.Pos() &&
				exitsEarly(ifStatement.ThenStatement) &&
				onMiss == triFalse
			gated = whenTrue || whenFalse || guardsRest
		}
		tsx.ForEachChild(node, visit)
	}
	visit(owner.Body())
	return gated
}

func outermostFunction(node *ast.Node) *ast.Node {
	var outer *ast.Node
	for current := tsx.FindAncestor(node, ast.IsFunctionLike); current != nil; current = tsx.FindAncestor(tsx.Parent(current), ast.IsFunctionLike) {
		outer = current
	}
	return outer
}

// codeWithoutComments is the source of a node without its comments. String and template literals stay, because an
// error-code comparison or a raw `FOR UPDATE` query states the protection in a literal. Comments are blanked in place
// so the code keeps its own spacing (`redis.watch(` must still read as written).
// The TypeScript walks the token tree and blanks the leading and trailing comments of every token; here every gap
// between a node's children is scanned for the comments the tokens in it leave. Blanking is per byte where the
// TypeScript blanks per UTF-16 unit, which no regular expression of protectionPattern can tell apart.
func codeWithoutComments(file *ast.SourceFile, node *ast.Node) string {
	text := file.Text()
	start := tsx.Start(file, node)
	end := node.End()
	characters := []byte(text[start:end])
	blank := func(from int, to int) {
		for index := from; index < to; index++ {
			if index >= start && index-start < len(characters) {
				characters[index-start] = ' '
			}
		}
	}
	scanGap := func(from int, to int) {
		for index := from; index < to; index++ {
			if text[index] != '/' || index+1 >= to {
				continue
			}
			switch text[index+1] {
			case '/':
				stop := index + 2
				for stop < to && !isLineBreakAt(text, stop) {
					stop++
				}
				blank(index, stop)
				index = stop - 1
			case '*':
				stop := to
				if closing := strings.Index(text[index+2:to], "*/"); closing >= 0 {
					stop = index + 2 + closing + 2
				}
				blank(index, stop)
				index = stop - 1
			}
		}
	}
	var walk func(current *ast.Node)
	walk = func(current *ast.Node) {
		previous := current.Pos()
		hasChildren := false
		tsx.ForEachChild(current, func(child *ast.Node) {
			hasChildren = true
			if child.Pos() > previous {
				scanGap(previous, child.Pos())
			}
			walk(child)
			if child.End() > previous {
				previous = child.End()
			}
		})
		if !hasChildren && holdsOwnText(current.Kind) {
			// A literal's own text may contain comment markers; only the trivia before it can hold a comment.
			scanGap(current.Pos(), tsx.Start(file, current))
			return
		}
		if current.End() > previous {
			scanGap(previous, current.End())
		}
	}
	walk(node)
	return string(characters)
}

// holdsOwnText is true for the tokens whose text is a literal rather than punctuation around children.
func holdsOwnText(kind ast.Kind) bool {
	switch kind {
	case ast.KindStringLiteral, ast.KindNoSubstitutionTemplateLiteral, ast.KindTemplateHead, ast.KindTemplateMiddle,
		ast.KindTemplateTail, ast.KindRegularExpressionLiteral, ast.KindNumericLiteral, ast.KindBigIntLiteral,
		ast.KindJsxText, ast.KindJsxTextAllWhiteSpaces:
		return true
	}
	return false
}

// isLineBreakAt reports a line terminator (\n, \r, U+2028, U+2029) at the byte offset.
func isLineBreakAt(text string, index int) bool {
	switch text[index] {
	case '\n', '\r':
		return true
	}
	return strings.HasPrefix(text[index:], "\u2028") || strings.HasPrefix(text[index:], "\u2029")
}

// protectedFunctions is memoized per outermost function so many writes in one function (a seed script) do not each
// rescan its text.
var protectedFunctions = rule.NewKey[map[*ast.Node]bool]("R-rel-orm-drizzle.protectedFunctions")

func isProtected(call *ast.Node, context *rule.Context) bool {
	outer := outermostFunction(call)
	if outer == nil {
		return false
	}
	memo := protectedFunctions.InProgram(context.Program, func() map[*ast.Node]bool { return map[*ast.Node]bool{} })
	result, known := memo[outer]
	if !known {
		result = protectionPattern.Test(codeWithoutComments(ast.GetSourceFileOfNode(outer), outer))
		memo[outer] = result
	}
	return result
}

// enforcesUnique is true when a unique index or primary key of the table is made only of looked-up fields: two rows with
// the same key cannot exist, so the second insert fails instead of duplicating.
func enforcesUnique(table *model.SchemaTable, fieldNames []string) bool {
	fieldMatches := func(column string) bool {
		if column == "" {
			return false
		}
		for _, field := range fieldNames {
			if field == column {
				return true
			}
			if declared, ok := table.Columns.Get(field); ok && declared.DbName == column {
				return true
			}
		}
		return false
	}
	for _, index := range table.Indexes {
		if !(index.Unique || index.Primary) || index.Predicate != "" || len(index.Keys) == 0 {
			continue
		}
		matches := true
		for _, key := range index.Keys {
			if !fieldMatches(key.Column) {
				matches = false
				break
			}
		}
		if matches {
			return true
		}
	}
	return false
}

// migrationEnforcesUnique: partial migration indexes cannot establish uniqueness outside their predicate.
func migrationEnforcesUnique(table *model.SchemaTable, fieldNames []string, context *rule.Context) bool {
	if table.File == "" {
		return false
	}
	root := schema.ProjectRootOf(context.FS(), table.File)
	if root == "" {
		return false
	}
	indexes := schema.MigrationIndexes(context, root)
	entry, found := indexes.Get(schema.TableKey(table.DbName))
	if !found {
		entry, found = indexes.Get(jskit.ToLowerCase(table.Name))
	}
	if !found || entry == nil {
		return false
	}
	columns := map[string]bool{}
	for _, field := range fieldNames {
		for _, name := range []string{field, dbNameOf(table, field)} {
			if name != "" {
				columns[jskit.ToLowerCase(name)] = true
			}
		}
	}
	hasColumn := func(column string) bool {
		return column != "" && columns[jskit.ToLowerCase(column)]
	}
	for _, index := range entry.Indexes {
		if !index.Unique || index.Predicate != "" {
			continue
		}
		matches := true
		for _, key := range index.Keys {
			if !hasColumn(key.Column) {
				matches = false
				break
			}
		}
		if matches {
			return true
		}
	}
	for _, index := range entry.Others {
		if !index.Unique || index.Partial || len(index.Keys) == 0 {
			continue
		}
		matches := true
		for _, key := range index.Keys {
			keyMatches := hasColumn(key.Column)
			if !keyMatches && len(key.Columns) > 0 {
				keyMatches = true
				for _, column := range key.Columns {
					if !hasColumn(column) {
						keyMatches = false
						break
					}
				}
			}
			if !keyMatches {
				matches = false
				break
			}
		}
		if matches {
			return true
		}
	}
	return false
}

// dbNameOf is `table.columns.get(field)?.dbName` with "" for undefined.
func dbNameOf(table *model.SchemaTable, field string) string {
	if column, ok := table.Columns.Get(field); ok {
		return column.DbName
	}
	return ""
}

func uniquenessVerdictOf(table *model.SchemaTable, fieldNames []string, context *rule.Context) uniquenessVerdict {
	if table == nil {
		return uniquenessVerdict{reason: "The schema is not available here, so whether this key already has a unique constraint is unknown."}
	}
	readsMigrations := table.Orm == model.SchemaOrmTypeorm || table.Orm == model.SchemaOrmSQL
	if enforcesUnique(table, fieldNames) || (readsMigrations && migrationEnforcesUnique(table, fieldNames, context)) {
		return uniquenessVerdict{enforced: true}
	}
	// Query builders have no model to read indexes from; only a migration can prove the key unique.
	if table.Orm == model.SchemaOrmSQL {
		return uniquenessVerdict{reason: "No model declares the indexes of `" + table.Name + "` and no migration here adds a unique index on this key, so one may still exist."}
	}
	if table.Complete != nil && !*table.Complete {
		return uniquenessVerdict{reason: "Some entity indexes could not be read, so a unique constraint may exist on this key."}
	}
	return uniquenessVerdict{}
}

func keyLabel(fieldNames []string) string {
	labels := make([]string, 0, len(fieldNames))
	for _, name := range fieldNames {
		labels = append(labels, "`"+name+"`")
	}
	return strings.Join(labels, " and ")
}

// Check is `check` of find-then-create.ts.
func Check(call *ast.Node, context *rule.Context) {
	creation := creationOf(call, context)
	if creation == nil {
		return
	}
	owner := tsx.FindAncestor(call, ast.IsFunctionLike)
	if !coresyntaxast.IsFunctionWithBody(owner) || isProtected(call, context) {
		return
	}
	var lookup *lookupSite
	for _, candidate := range lookupsIn(owner, context) {
		if candidate.model != creation.model || candidate.call.End() > call.Pos() {
			continue
		}
		agrees := true
		candidate.fields.Each(func(name string, value string) {
			if creationValue, ok := creation.fields.Get(name); !ok || creationValue != value {
				agrees = false
			}
		})
		if agrees && dependsOnLookup(candidate, creation, owner) {
			lookup = candidate
			break
		}
	}
	if lookup == nil {
		return
	}
	if creation.library == libraryRedis {
		reportRedis(lookup, creation, context)
		return
	}
	fieldNames := lookup.fields.Keys()
	table := lookup.table
	if table == nil {
		table = creation.table
	}
	verdict := uniquenessVerdictOf(table, fieldNames, context)
	if verdict.enforced {
		return
	}
	reason := verdict.reason
	if creation.library == libraryMongodb {
		reason = mongodbReason
	}
	context.Report(
		creation.node,
		findThenCreateRuleID,
		"`"+lookup.method+"` looks for "+keyLabel(fieldNames)+" and `"+creation.method+"` inserts when nothing is found, but two requests can both find nothing and both insert, leaving a duplicate. "+
			fixAdvice(creation.library, keyLabel(fieldNames))+
			"Skip it only when a serializable transaction or a lock already guards the pair.",
		reason,
		nil,
	)
}

// reportRedis: Redis has no schema: the race is certain once the same key is read and then written as a claim.
func reportRedis(lookup *lookupSite, creation *creationSite, context *rule.Context) {
	key, _ := lookup.fields.Get("key")
	// A template-literal key holds backticks, so it needs a longer code span.
	keyCode := "`" + key + "`"
	if strings.Contains(key, "`") {
		keyCode = "`` " + key + " ``"
	}
	context.Report(
		creation.node,
		findThenCreateRuleID,
		"`"+lookup.method+"` checks "+keyCode+" and `set` claims it when it is missing, but two requests can both see it missing and both claim it. "+
			"Write it in one step with `set(key, value, 'NX')` (ioredis) or `set(key, value, { NX: true })` (node-redis) and act only when the reply is `OK`.",
		"",
		nil,
	)
}
