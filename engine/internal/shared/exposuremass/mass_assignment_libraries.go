// mass-assignment: the written data of query builders and drivers (Drizzle, Knex, Kysely, MikroORM,
// Objection, the MongoDB driver, mysql/mysql2 and postgres.js). Each call is recognised from the
// package its chain starts at, through imports, require() calls, const initialisers or installed
// types.
package exposuremass

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/scopedrizzle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sql"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// family is the TypeScript `Family | undefined`; "" is undefined.
type family string

const (
	familyDrizzle   family = "drizzle"
	familyKnex      family = "knex"
	familyKysely    family = "kysely"
	familyMikroOrm  family = "mikro-orm"
	familyObjection family = "objection"
	familyMongodb   family = "mongodb"
	familyMysql     family = "mysql"
	familyPostgres  family = "postgres"
)

// Bounds the const and class aliases followed back to the package a chain starts at.
const maxAliasDepth = 4

// Argument position of the written data per method.
var knexDataIndex = map[string]int{"insert": 0, "update": 0, "merge": 0}
var objectionDataIndex = map[string]int{
	"insert":              0,
	"insertAndFetch":      0,
	"patch":               0,
	"patchAndFetch":       0,
	"update":              0,
	"updateAndFetch":      0,
	"insertGraph":         0,
	"insertGraphAndFetch": 0,
	"upsertGraph":         0,
	"upsertGraphAndFetch": 0,
	"patchAndFetchById":   1,
	"updateAndFetchById":  1,
}
var mongodbReplaceIndex = map[string]int{
	"insertOne":         0,
	"insertMany":        0,
	"replaceOne":        1,
	"findOneAndReplace": 1,
}
var mongodbUpdateMethods = map[string]bool{"updateOne": true, "updateMany": true, "findOneAndUpdate": true}

// Update operators whose value names the fields it changes, so a request object there picks them.
var mongodbFieldOperators = []string{
	"$set",
	"$setOnInsert",
	"$inc",
	"$bit",
	"$mul",
	"$min",
	"$max",
	"$unset",
	"$rename",
	"$currentDate",
	"$push",
	"$addToSet",
	"$pull",
	"$pullAll",
	"$pop",
}

// The builder call that makes `.values()` or `.set()` an insert or update.
var builderStarts = map[family]map[string]map[string]bool{
	familyDrizzle: {"values": {"insert": true}, "set": {"update": true}},
	familyKysely:  {"values": {"insertInto": true, "replaceInto": true}, "set": {"updateTable": true}},
}

var dataMethods = func() map[string]bool {
	methods := map[string]bool{"values": true, "set": true, "create": true, "assign": true, "query": true}
	for method := range knexDataIndex {
		methods[method] = true
	}
	for method := range objectionDataIndex {
		methods[method] = true
	}
	for method := range mongodbReplaceIndex {
		methods[method] = true
	}
	for method := range mongodbUpdateMethods {
		methods[method] = true
	}
	return methods
}()

// mysqlPlaceholderPattern is /\?\??/g. Go's regexp is enough: the pattern has no class, boundary or lookaround, and
// its offsets are bytes like the offsets of the SQL tokens they are compared with.
var mysqlPlaceholderPattern = regexp.MustCompile(`\?\??`)
var mysqlUpsertKeywords = []string{"ON", "DUPLICATE", "KEY", "UPDATE"}

// postgres.js `sql(object)` right after these becomes the column list and values of every key.
// The table may carry an alias (`update users u set`, `insert into users as u`).
var postgresWriteContext = jsre.MustCompile(
	`(?:\binsert\s+into\s+\S+(?:\s+as\s+\w+)?|\bupdate\s+(?:only\s+)?\S+(?:\s+(?:as\s+)?\w+)?\s+set)\s*$`, "i")

// familyOf: "" is undefined.
func familyOf(module string) family {
	if module == "" {
		return ""
	}
	if module == "drizzle-orm" || strings.HasPrefix(module, "drizzle-orm/") {
		return familyDrizzle
	}
	if strings.HasPrefix(module, "@mikro-orm/") {
		return familyMikroOrm
	}
	if module == "mysql" || module == "mysql2" || strings.HasPrefix(module, "mysql2/") {
		return familyMysql
	}
	switch module {
	case "knex":
		return familyKnex
	case "kysely":
		return familyKysely
	case "objection":
		return familyObjection
	case "mongodb":
		return familyMongodb
	case "postgres":
		return familyPostgres
	}
	return ""
}

// moduleOf is `binding?.module` for a library call: "" is undefined.
func moduleOf(libraryCall *model.LibraryCall) string {
	if libraryCall == nil || libraryCall.Module == nil {
		return ""
	}
	return *libraryCall.Module
}

// `class User extends Model` with `Model` imported from a package: the package of `User.query()`.
func classBaseModule(identifier *ast.Node, context *model.SecurityRuleContext, depth int) family {
	symbol := context.Checker.GetSymbolAtLocation(identifier)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = context.Checker.GetAliasedSymbol(symbol)
	}
	if symbol == nil {
		return ""
	}
	declarationIndex := slices.IndexFunc(symbol.Declarations, ast.IsClassDeclaration)
	if declarationIndex < 0 {
		return ""
	}
	var base *ast.Node
	heritageClauses := symbol.Declarations[declarationIndex].AsClassDeclaration().HeritageClauses
	if heritageClauses != nil {
		clauseIndex := slices.IndexFunc(heritageClauses.Nodes, func(clause *ast.Node) bool {
			return clause.AsHeritageClause().Token == ast.KindExtendsKeyword
		})
		if clauseIndex >= 0 {
			if types := heritageClauses.Nodes[clauseIndex].AsHeritageClause().Types; types != nil && len(types.Nodes) > 0 {
				base = types.Nodes[0]
			}
		}
	}
	if base == nil {
		return ""
	}
	return chainFamily(base.Expression(), context, depth+1)
}

// The library a call chain starts at: `db.insert(t)` after `const db = drizzle(pool)`, or
// `client.db().collection('c')` after `const client = new MongoClient(url)`.
func chainFamily(expression *ast.Node, context *model.SecurityRuleContext, depth int) family {
	if depth > maxAliasDepth {
		return ""
	}
	node := secexposure.UnwrapAwaited(expression)
	for ast.IsCallExpression(node) || ast.IsNewExpression(node) || ast.IsPropertyAccessExpression(node) {
		// `require('knex')({ client: 'pg' })`: the CommonJS form of an import.
		if securitybindings.IsRequireCall(node) {
			return familyOf(securitybindings.ModuleName(tsx.Arguments(node)[0].Text()))
		}
		if !ast.IsPropertyAccessExpression(node) {
			if found := familyOf(moduleOf(context.LibraryCall(node))); found != "" {
				return found
			}
		}
		node = secexposure.UnwrapAwaited(node.Expression())
	}
	if !ast.IsIdentifier(node) {
		return ""
	}
	if initializer := injection.InitializerOf(node, context.Checker); initializer != nil {
		return chainFamily(initializer, context, depth+1)
	}
	var module string
	if binding := securitybindings.ImportedFrom(node, context.Checker); binding != nil {
		module = binding.Module
	}
	if found := familyOf(module); found != "" {
		return found
	}
	return classBaseModule(node, context, depth)
}

func receiverOf(call *ast.Node) *ast.Node {
	callee := secexposure.UnwrapAwaited(call.Expression())
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Expression()
	}
	return nil
}

func callFamily(call *ast.Node, context *model.SecurityRuleContext) family {
	if found := familyOf(moduleOf(context.LibraryCall(call))); found != "" {
		return found
	}
	if receiver := receiverOf(call); receiver != nil {
		return chainFamily(receiver, context, 0)
	}
	return ""
}

func dataAt(call *ast.Node, index int) []*ast.Node {
	arguments := tsx.Arguments(call)
	if index < len(arguments) {
		return []*ast.Node{arguments[index]}
	}
	return []*ast.Node{}
}

// argumentAt is `call.arguments[index]`, nil for undefined.
func argumentAt(call *ast.Node, index int) *ast.Node {
	arguments := tsx.Arguments(call)
	if index < len(arguments) {
		return arguments[index]
	}
	return nil
}

// A method called earlier in the same chain: `insert` in `db.insert(t).values(body)`, also when the
// builder was stored first (`const query = db.insert(t); query.values(body)`).
func chainCalls(call *ast.Node, names map[string]bool, context *model.SecurityRuleContext) bool {
	node := receiverOf(call)
	for aliases := 0; node != nil && aliases <= maxAliasDepth; aliases++ {
		found, root := walkChain(node, names)
		if found {
			return true
		}
		var stored *ast.Node
		if ast.IsIdentifier(root) {
			stored = injection.InitializerOf(root, context.Checker)
		}
		node = nil
		if stored != nil {
			node = secexposure.UnwrapAwaited(stored)
		}
	}
	return false
}

// Walks one call chain down to its root, noting whether it calls one of `names` on the way.
func walkChain(start *ast.Node, names map[string]bool) (found bool, root *ast.Node) {
	node := start
	for ast.IsCallExpression(node) || ast.IsPropertyAccessExpression(node) {
		if ast.IsCallExpression(node) {
			if name, ok := secexposure.MethodName(node); ok && name != "" && names[name] {
				return true, node
			}
		}
		node = secexposure.UnwrapAwaited(node.Expression())
	}
	return false, node
}

func builderData(call *ast.Node, libraryFamily family, method string, context *model.SecurityRuleContext) []*ast.Node {
	starts := builderStarts[libraryFamily][method]
	if starts != nil && chainCalls(call, starts, context) {
		return dataAt(call, 0)
	}
	return []*ast.Node{}
}

// `em.create(Entity, data)` and `repository.create(data)`; `em.assign(entity, data)` and
// `wrap(entity).assign(data)`.
func mikroOrmData(call *ast.Node, method string, context *model.SecurityRuleContext) []*ast.Node {
	library := context.LibraryCall(call)
	if method == "create" {
		index := 1
		if library != nil && library.Exported != nil && strings.HasSuffix(*library.Exported, "Repository") {
			index = 0
		}
		return dataAt(call, index)
	}
	if method != "assign" {
		return []*ast.Node{}
	}
	receiver := secexposure.UnwrapAwaited(receiverOf(call))
	stored := receiver
	if receiver != nil && ast.IsIdentifier(receiver) {
		stored = injection.InitializerOf(receiver, context.Checker)
	}
	var wrapped *ast.Node
	if stored != nil {
		wrapped = secexposure.UnwrapAwaited(stored)
	}
	var factory *model.ModuleBinding
	if wrapped != nil && ast.IsCallExpression(wrapped) {
		factory = coresyntaxast.ImportedMember(wrapped.Expression(), context.Checker)
	}
	if factory != nil && factory.Exported != nil && *factory.Exported == "wrap" && familyOf(factory.Module) == familyMikroOrm {
		return dataAt(call, 0)
	}
	return dataAt(call, 1)
}

// UpdateDocumentData returns the written data of an update document literal: the value of each field operator
// (`$set: data`, `$inc: data`) and any object spread into the document, whose keys pick the operators.
func UpdateDocumentData(update *ast.Node) []*ast.Node {
	properties := update.Properties()
	spreads := []*ast.Node{}
	for _, property := range properties {
		if ast.IsSpreadAssignment(property) {
			spreads = append(spreads, property.Expression())
		}
	}
	operands := []*ast.Node{}
	for _, operator := range mongodbFieldOperators {
		property, unknown := coresyntaxast.EffectiveProperty(update, operator, nil, 0)
		if unknown {
			property = lastPropertyNamed(properties, operator)
		}
		if property == nil {
			continue
		}
		if ast.IsPropertyAssignment(property) {
			operands = append(operands, property.Initializer())
		} else if ast.IsShorthandPropertyAssignment(property) {
			operands = append(operands, property.Name())
		}
	}
	return append(operands, spreads...)
}

// lastPropertyNamed is the last property with that static name, or nil.
func lastPropertyNamed(properties []*ast.Node, wanted string) *ast.Node {
	for position := len(properties) - 1; position >= 0; position-- {
		if name, ok := coresyntaxast.StaticPropertyName(properties[position].Name(), nil); ok && name == wanted {
			return properties[position]
		}
	}
	return nil
}

// `updateOne(filter, { $set: data })` writes `data`; `updateOne(filter, data)` lets the caller
// choose the operators too.
func mongodbData(call *ast.Node, method string, context *model.SecurityRuleContext) []*ast.Node {
	if index, ok := mongodbReplaceIndex[method]; ok {
		return dataAt(call, index)
	}
	if !mongodbUpdateMethods[method] {
		return []*ast.Node{}
	}
	if update := secexposure.ObjectLiteralOf(argumentAt(call, 1), context.Checker); update != nil {
		return UpdateDocumentData(update)
	}
	return dataAt(call, 1)
}

func followsMysqlObjectClause(token model.MysqlToken, index int, tokens []model.MysqlToken) bool {
	if token.Type != model.MysqlTokenTypePunct || token.Value != "?" {
		return false
	}
	if index < 1 {
		return false
	}
	previous := tokens[index-1]
	if previous.Type != model.MysqlTokenTypeWord || previous.End == token.Start {
		return false
	}
	if previous.Upper == "SET" {
		return true
	}
	clauseStart := index - len(mysqlUpsertKeywords)
	if clauseStart < 0 {
		return false
	}
	for offset, word := range mysqlUpsertKeywords {
		keyword := tokens[clauseStart+offset]
		if keyword.Type != model.MysqlTokenTypeWord || keyword.Upper != word {
			return false
		}
	}
	return true
}

// SQL tokens identify actual clauses. The driver also counts placeholders in quoted strings and
// comments when it formats query bindings, so compute binding positions from the original text.
func objectPlaceholderPositions(text string) []int {
	tokens := sql.TokenizeRange(text, 0, len(text))
	objectOffsets := map[int]bool{}
	for index, token := range tokens {
		if followsMysqlObjectClause(token, index, tokens) {
			objectOffsets[token.Start] = true
		}
	}
	positions := []int{}
	for position, match := range mysqlPlaceholderPattern.FindAllStringIndex(text, -1) {
		if match[1]-match[0] == 1 && objectOffsets[match[0]] {
			positions = append(positions, position)
		}
	}
	return positions
}

// `conn.query('INSERT INTO t SET ?', [data])` or `conn.query({ sql, values })`. Only `query` expands
// objects (prepared `execute` does not), and only literal SQL text, also held in a `const`, is read.
func mysqlData(call *ast.Node, method string, context *model.SecurityRuleContext) []*ast.Node {
	if method != "query" {
		return []*ast.Node{}
	}
	found := scopedrizzle.SqlAndValues(call, context)
	if found.Sql == nil || found.Values == nil {
		return []*ast.Node{}
	}
	positions := objectPlaceholderPositions(*found.Sql)
	list := scopedrizzle.BoundList(found.Values, context)
	if list == nil {
		if slices.Contains(positions, 0) {
			return []*ast.Node{found.Values}
		}
		return []*ast.Node{}
	}
	bound := scopedrizzle.ListBindings(list, len(mysqlPlaceholderPattern.FindAllStringIndex(*found.Sql, -1)))
	elements := []*ast.Node{}
	for _, position := range positions {
		if position < len(bound) && bound[position] != nil {
			elements = append(elements, bound[position])
		}
	}
	return elements
}

// The template text before `span`, with earlier substitutions stood in for by `x`; ok is false for undefined.
func textBefore(template *ast.Node, span *ast.Node) (text string, ok bool) {
	body := template.AsTaggedTemplateExpression().Template
	if !ast.IsTemplateExpression(body) {
		return "", false
	}
	templateExpression := body.AsTemplateExpression()
	spans := templateExpression.TemplateSpans.Nodes
	index := slices.Index(spans, span)
	// `templateSpans.slice(0, index)`: an index of -1 would drop the last span, as slice does.
	end := index
	if index < 0 {
		end = max(len(spans)+index, 0)
	}
	var before strings.Builder
	before.WriteString(templateExpression.Head.Text())
	for _, earlier := range spans[:end] {
		before.WriteString("x" + earlier.AsTemplateSpan().Literal.Text())
	}
	return before.String(), true
}

// “ sql`insert into t ${sql(data)}` “ or “ sql`update t set ${sql(data)}` “; naming the
// columns, `sql(data, 'a', 'b')`, limits the write to them.
func postgresData(call *ast.Node, context *model.SecurityRuleContext) []*ast.Node {
	if len(tsx.Arguments(call)) != 1 || !ast.IsIdentifier(tsx.Unreparse(call.Expression())) {
		return []*ast.Node{}
	}
	span := tsx.Parent(call)
	if !ast.IsTemplateSpan(span) || tsx.Unreparse(span.Expression()) != call {
		return []*ast.Node{}
	}
	tagged := tsx.Parent(tsx.Parent(span))
	if !ast.IsTaggedTemplateExpression(tagged) {
		return []*ast.Node{}
	}
	before, ok := textBefore(tagged, span)
	if !ok || !postgresWriteContext.Test(before) {
		return []*ast.Node{}
	}
	if chainFamily(tsx.Unreparse(call.Expression()), context, 0) == familyPostgres {
		return dataAt(call, 0)
	}
	return []*ast.Node{}
}

// LibraryWrites returns the expressions a library call writes as data.
func LibraryWrites(call *ast.Node, context *model.SecurityRuleContext) []*ast.Node {
	method, ok := secexposure.MethodName(call)
	if !ok {
		return postgresData(call, context)
	}
	if !dataMethods[method] {
		return []*ast.Node{}
	}
	libraryFamily := callFamily(call, context)
	if libraryFamily == familyDrizzle || libraryFamily == familyKysely {
		return builderData(call, libraryFamily, method, context)
	}
	if index, has := knexDataIndex[method]; libraryFamily == familyKnex && has {
		return dataAt(call, index)
	}
	if index, has := objectionDataIndex[method]; libraryFamily == familyObjection && has {
		return dataAt(call, index)
	}
	switch libraryFamily {
	case familyMikroOrm:
		return mikroOrmData(call, method, context)
	case familyMongodb:
		return mongodbData(call, method, context)
	case familyMysql:
		return mysqlData(call, method, context)
	}
	return []*ast.Node{}
}
