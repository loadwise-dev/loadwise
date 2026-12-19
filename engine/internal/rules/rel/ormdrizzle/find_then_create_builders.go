// Port of lib/performance/orm/find-then-create-builders.ts.

package ormdrizzle

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/schema"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// builderLibrary is `Extract<FindCreateLibrary, 'knex' | 'kysely' | 'objection'>`.
type builderLibrary = findCreateLibrary

// chainSourceOf is the TS `ChainSource`: what a builder chain reads from, a table name (Knex, Kysely) or a model class
// (Objection).
type chainSourceOf struct {
	model string
	// table is "" where TypeScript has undefined (every reader tests it for truthiness).
	table  string
	fields fieldValues
}

// Each library ships under the npm package of the same name.
var builderLibraries = []builderLibrary{libraryKnex, libraryKysely, libraryObjection}
var lookupEnds = map[builderLibrary]map[string]bool{
	libraryKnex:      {"first": true},
	libraryKysely:    {"executeTakeFirst": true},
	libraryObjection: {"first": true, "findOne": true},
}
var knexInserts = map[string]bool{"insert": true}
var objectionInserts = map[string]bool{"insert": true, "insertAndFetch": true}

// Chain steps that do not change which rows the lookup matches.
var passThrough = map[string]bool{
	"select": true, "columns": true, "column": true, "selectAll": true, "limit": true, "transacting": true, "forUpdate": true,
}
var whereSteps = map[string]bool{"where": true, "andWhere": true}
var tableSteps = map[string]bool{"from": true, "table": true, "into": true}

// Steps after an insert that settle a duplicate key instead of failing or duplicating.
var conflictSteps = map[string]bool{"onConflict": true, "onDuplicateKeyUpdate": true, "ignore": true}
var plainName = jsre.MustCompile(`^[\w.]+$`, "")

// columnName is "" and false where TypeScript returns undefined.
func columnName(argument *ast.Node) (string, bool) {
	text, ok := perfanalysis.StringValue(argument)
	if !ok || text == "" || !plainName.Test(text) {
		return "", false
	}
	// A name ending in "." slices to "", which every reader treats as undefined.
	column := text[strings.LastIndex(text, ".")+1:]
	return column, column != ""
}

// addWhere handles `.where({ a, b })`, `.where('a', v)` and `.where('a', '=', v)`; Kysely only has the last form.
func addWhere(fields fieldValues, call *ast.Node, library builderLibrary, context *rule.Context) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) == 1 && library != libraryKysely {
		object := whereFields(skipOuterExpressions(arguments[0]), context)
		if object == nil {
			return false
		}
		object.Each(func(name string, value string) {
			fields.Set(name[strings.LastIndex(name, ".")+1:], value)
		})
		return true
	}
	var first *ast.Node
	if len(arguments) > 0 {
		first = arguments[0]
	}
	column, hasColumn := columnName(first)
	isPair := len(arguments) == 2 && library != libraryKysely
	isEquality := false
	if len(arguments) == 3 {
		operator, ok := perfanalysis.StringValue(arguments[1])
		isEquality = ok && operator == "="
	}
	if !hasColumn || column == "" || !(isPair || isEquality) {
		return false
	}
	fields.Set(column, normalized(arguments[len(arguments)-1]))
	return true
}

// objectionTableName reads `static tableName = 'users'` on an Objection model class; "" where TypeScript returns
// undefined.
func objectionTableName(modelClass *ast.Node, context *rule.Context) string {
	symbol := perfanalysis.ResolvedSymbol(modelClass, context.Checker)
	if symbol == nil {
		return ""
	}
	var declaration *ast.Node
	for _, candidate := range symbol.Declarations {
		if ast.IsClassDeclaration(candidate) {
			declaration = candidate
			break
		}
	}
	if declaration == nil {
		return ""
	}
	for _, candidate := range declaration.Members() {
		if !ast.IsPropertyDeclaration(candidate) {
			continue
		}
		if name, ok := perfanalysis.PropertyName(candidate); !ok || name != "tableName" ||
			!ast.HasSyntacticModifier(candidate, ast.ModifierFlagsStatic) {
			continue
		}
		table, _ := perfanalysis.StringValue(candidate.Initializer())
		return table
	}
	return ""
}

// chainSource walks a builder chain back to its source: `knex('t')`, `trx('t')`, `knex.from('t')`,
// `db.selectFrom('t')` or `Model.query()`. Any step that is not an equality filter or a plain projection makes the
// chain unknown. A nil fields is the omitted argument; nil is returned where TypeScript returns undefined.
func chainSource(receiver *ast.Node, library builderLibrary, context *rule.Context, fields fieldValues) *chainSourceOf {
	if fields == nil {
		fields = jskit.NewMap[string, string]()
	}
	current := skipOuterExpressions(receiver)
	if !ast.IsCallExpression(current) {
		return nil
	}
	callee := tsx.Unreparse(current.Expression())
	arguments := tsx.Arguments(current)
	var first *ast.Node
	if len(arguments) > 0 {
		first = arguments[0]
	}
	if !ast.IsPropertyAccessExpression(callee) {
		table := ""
		if _, ok := columnName(first); ok {
			table, _ = perfanalysis.StringValue(first)
		}
		if library == libraryKnex && table != "" && len(arguments) == 1 {
			return &chainSourceOf{model: table, table: table, fields: fields}
		}
		return nil
	}
	step := callee.Name().Text()
	calleeReceiver := tsx.Unreparse(callee.Expression())
	if library == libraryObjection && step == "query" && ast.IsIdentifier(calleeReceiver) {
		return &chainSourceOf{model: calleeReceiver.Text(), table: objectionTableName(calleeReceiver, context), fields: fields}
	}
	if library == libraryKysely && step == "selectFrom" {
		table, _ := perfanalysis.StringValue(first)
		if table != "" && plainName.Test(table) {
			return &chainSourceOf{model: table, table: table, fields: fields}
		}
		return nil
	}
	if library == libraryKnex && tableSteps[step] {
		table, _ := perfanalysis.StringValue(first)
		if table != "" && plainName.Test(table) {
			return &chainSourceOf{model: table, table: table, fields: fields}
		}
		return nil
	}
	if whereSteps[step] {
		if !addWhere(fields, current, library, context) {
			return nil
		}
	} else if !passThrough[step] {
		// `this.knex('t')`: a client reached through a property is the source when it takes one table.
		table, _ := perfanalysis.StringValue(first)
		isClient := library == libraryKnex && len(arguments) == 1 && !ast.IsCallExpression(calleeReceiver)
		if isClient && table != "" && plainName.Test(table) {
			return &chainSourceOf{model: table, table: table, fields: fields}
		}
		return nil
	}
	return chainSource(callee.Expression(), library, context, fields)
}

// libraryOf is "" and false where TypeScript returns undefined.
func libraryOf(access *ast.Node, context *rule.Context) (builderLibrary, bool) {
	for _, library := range builderLibraries {
		if perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{string(library)}) {
			return library, true
		}
	}
	return "", false
}

// tableFor is nil where TypeScript returns undefined.
func tableFor(source *chainSourceOf, call *ast.Node) *model.SchemaTable {
	if source.table == "" {
		return nil
	}
	table := schema.CreateTable(schema.TableInit{Name: source.table, File: ast.GetSourceFileOfNode(call).FileName()})
	table.Orm = model.SchemaOrmSQL
	return table
}

func settlesConflict(call *ast.Node) bool {
	current := call
	for {
		access := tsx.Parent(current)
		if !ast.IsPropertyAccessExpression(access) || !ast.IsCallExpression(tsx.Parent(access)) {
			return false
		}
		if conflictSteps[access.Name().Text()] {
			return true
		}
		current = tsx.Parent(access)
	}
}

// builderLookupOf is a Knex or Objection `first()`, or a Kysely `executeTakeFirst()`, after equality filters only; nil
// where TypeScript returns undefined.
func builderLookupOf(call *ast.Node, context *rule.Context) *lookupSite {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) {
		return nil
	}
	method := access.Name().Text()
	anyEnd := false
	for _, methods := range lookupEnds {
		anyEnd = anyEnd || methods[method]
	}
	if !anyEnd {
		return nil
	}
	library, ok := libraryOf(access, context)
	if !ok || !lookupEnds[library][method] {
		return nil
	}
	fields := jskit.NewMap[string, string]()
	if method == "findOne" && !addWhere(fields, call, library, context) {
		return nil
	}
	source := chainSource(access.Expression(), library, context, fields)
	if source == nil || source.fields.Len() == 0 {
		return nil
	}
	return &lookupSite{
		library: library,
		model:   string(library) + ":" + source.model,
		table:   tableFor(source, call),
		call:    call,
		method:  method,
		fields:  source.fields,
	}
}

// builderCreationOf is a Knex or Objection `insert({...})`, or a Kysely `insertInto(t).values({...})`, with no
// conflict clause; nil where TypeScript returns undefined.
func builderCreationOf(call *ast.Node, context *rule.Context) *creationSite {
	access := tsx.Unreparse(call.Expression())
	arguments := tsx.Arguments(call)
	if !ast.IsPropertyAccessExpression(access) || len(arguments) != 1 {
		return nil
	}
	method := access.Name().Text()
	if method != "values" && !objectionInserts[method] {
		return nil
	}
	library, ok := libraryOf(access, context)
	if !ok || settlesConflict(call) {
		return nil
	}
	fields := objectFields(skipOuterExpressions(arguments[0]), plainValue)
	if fields == nil {
		return nil
	}
	if library == libraryKysely {
		into := skipOuterExpressions(access.Expression())
		if method != "values" || !ast.IsCallExpression(into) || !ast.IsPropertyAccessExpression(tsx.Unreparse(into.Expression())) {
			return nil
		}
		intoAccess := tsx.Unreparse(into.Expression())
		if intoAccess.Name().Text() != "insertInto" {
			return nil
		}
		table, _ := perfanalysis.StringValue(firstArgument(into))
		if table == "" || !plainName.Test(table) {
			return nil
		}
		source := &chainSourceOf{model: table, table: table, fields: fields}
		return &creationSite{
			library: library,
			model:   "kysely:" + table,
			table:   tableFor(source, call),
			node:    intoAccess.Name(),
			method:  "insertInto",
			fields:  fields,
		}
	}
	inserts := objectionInserts
	if library == libraryKnex {
		inserts = knexInserts
	}
	if !inserts[method] {
		return nil
	}
	source := chainSource(access.Expression(), library, context, nil)
	if source == nil || source.fields.Len() > 0 {
		return nil
	}
	return &creationSite{
		library: library,
		model:   string(library) + ":" + source.model,
		table:   tableFor(source, call),
		node:    access.Name(),
		method:  method,
		fields:  fields,
	}
}
