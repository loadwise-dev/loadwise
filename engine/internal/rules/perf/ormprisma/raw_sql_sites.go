// Port of lib/performance/schema/raw-sql-sites.ts.
package ormprisma

import (
	"fmt"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sql"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The one table a statement reads, with the names that can qualify its columns.
type rawTableReference struct {
	relname    string
	schemaname *string
	alias      model.PgStatementNode
}

type rawStatementParts struct {
	relation *rawTableReference
	where    model.PgStatementNode
	sort     []model.PgStatementNode
	limited  bool
}

type resolvedTable struct {
	table *model.SchemaTable
	// Database column name to model field name, when the model maps them.
	byDbName map[string]string
}

type rawContext struct {
	resolvedTable
	qualifiers map[string]bool
}

type rawCondition struct {
	column      string
	kind        model.ConditionKind
	operator    string
	insensitive bool
	expression  string
}

// Raw SQL sites: a literal Postgres statement passed to a driver or ORM escape hatch. Coverage
// rules need a table model, which only a Prisma schema or a snapshot provides; without one the site
// is marked modelless.
func rawMethods(method string) ([]string, bool) {
	switch method {
	case "query":
		return []string{"pg", "@types/pg", "typeorm", "sequelize", "@sequelize/core", "sequelize-typescript"}, true
	case "$queryRawUnsafe", "$executeRawUnsafe":
		return nil, true
	default:
		return nil, false
	}
}

func rawDialect(fileSystem vfs.FS, access *ast.Node, packages []string, root string, typeChecker *checker.Checker) string {
	if packages == nil {
		if schema := LoadPrismaSchema(fileSystem, root); schema != nil && schema.Dialect != nil {
			return *schema.Dialect
		}
		return ""
	}
	if !perfanalysis.DeclaredInPackage(fileSystem, access, typeChecker, packages) {
		return ""
	}
	if perfanalysis.DeclaredInPackage(fileSystem, access, typeChecker, []string{"pg", "@types/pg"}) {
		return "postgres"
	}
	return schema.ProjectDialect(fileSystem, root)
}

// A Prisma client belongs to the project whose schema generated it, which may not be the calling
// file's.
func rootFile(access *ast.Node, typeChecker *checker.Checker) string {
	packages, _ := rawMethods(access.Name().Text())
	if packages == nil {
		if symbol := perfanalysis.ResolvedSymbol(access, typeChecker); symbol != nil && len(symbol.Declarations) > 0 {
			return ast.GetSourceFileOfNode(symbol.Declarations[0]).FileName()
		}
	}
	return ast.GetSourceFileOfNode(access).FileName()
}

func parse(context *rule.Context, text string) model.PgStatementNode {
	defer func() {
		if failure := recover(); failure != nil {
			if _, unported := failure.(rule.NotPortedError); unported {
				panic(failure)
			}
			// The parser loads asynchronously; a scan that did not load it has no raw SQL coverage.
			context.Program.Note(fmt.Sprintf("Note: the SQL parser is not available (%v); skipped the raw SQL checks.", failure))
		}
	}()
	statements := sql.ParseStatementsFor(context.Scan.SQLParser, text)
	if len(statements) != 1 || statements[0].Error != nil {
		return nil
	}
	return statements[0].Node
}

// PgStatementNode is the parser's JSON object. Missing fields act like optional chaining.
func pgNode(node model.PgStatementNode, path ...string) model.PgStatementNode {
	for _, field := range path {
		node, _ = node[field].(model.PgStatementNode)
	}
	return node
}

func pgList(value any) []model.PgStatementNode {
	switch items := value.(type) {
	case []model.PgStatementNode:
		return items
	case []any:
		nodes := make([]model.PgStatementNode, len(items))
		for i, item := range items {
			nodes[i], _ = item.(model.PgStatementNode)
		}
		return nodes
	}
	return nil
}

func pgOperator(expression model.PgStatementNode) string {
	names := pgList(expression["name"])
	if len(names) == 0 {
		return ""
	}
	operator, _ := pgNode(names[0], "String")["sval"].(string)
	return operator
}

// The statement's one table and the parts the rules read; joins, set operations and subqueries are
// skipped.
func tableReference(relation model.PgStatementNode) *rawTableReference {
	name, found := relation["relname"].(string)
	if !found {
		return nil
	}
	reference := &rawTableReference{relname: name, alias: pgNode(relation, "alias")}
	if schemaName, present := relation["schemaname"].(string); present {
		reference.schemaname = &schemaName
	}
	return reference
}

func statementParts(node model.PgStatementNode) *rawStatementParts {
	if selection := pgNode(node, "SelectStmt"); selection != nil {
		sources := pgList(selection["fromClause"])
		if selection["op"] != "SETOP_NONE" || len(sources) != 1 {
			return nil
		}
		relation := tableReference(pgNode(sources[0], "RangeVar"))
		if relation == nil {
			return nil
		}
		return &rawStatementParts{
			relation: relation, where: pgNode(selection, "whereClause"),
			sort: pgList(selection["sortClause"]), limited: selection["limitCount"] != nil,
		}
	}
	modify := pgNode(node, "UpdateStmt")
	extraSources := pgList(modify["fromClause"])
	if modify == nil {
		modify = pgNode(node, "DeleteStmt")
		extraSources = pgList(modify["usingClause"])
	}
	if modify != nil && len(extraSources) == 0 {
		relation := tableReference(pgNode(modify, "relation"))
		if relation != nil {
			return &rawStatementParts{relation: relation, where: pgNode(modify, "whereClause")}
		}
	}
	return nil
}

func snapshotTable(context *rule.Context, relation *rawTableReference) *model.SchemaTable {
	snapshot := schema.CurrentSnapshot(context.Scan)
	if snapshot == nil || schema.SnapshotTableEntry(snapshot, relation.relname, relation.schemaname) == nil {
		return nil
	}
	table := schema.CreateTable(schema.TableInit{Name: relation.relname, Dialect: snapshot.Dialect})
	table.Orm = model.SchemaOrmSQL
	return table
}

func resolveTable(context *rule.Context, relation *rawTableReference, root string) resolvedTable {
	prismaSchema := LoadPrismaSchema(prismaFileSystem(context), root)
	qualified := relation.relname
	if relation.schemaname != nil && *relation.schemaname != "" {
		qualified = *relation.schemaname + "." + relation.relname
	}
	if prismaSchema != nil {
		var publicFallback *model.SchemaTable
		for _, candidate := range prismaSchema.Models.Values() {
			if candidate.DbName == qualified {
				return resolvedTable{table: candidate, byDbName: dbNameIndex(context, candidate)}
			}
			if publicFallback == nil && relation.schemaname != nil && *relation.schemaname == "public" && candidate.DbName == relation.relname {
				publicFallback = candidate
			}
		}
		if publicFallback != nil {
			return resolvedTable{table: publicFallback, byDbName: dbNameIndex(context, publicFallback)}
		}
	}
	if fromSnapshot := snapshotTable(context, relation); fromSnapshot != nil {
		return resolvedTable{table: fromSnapshot}
	}
	table := schema.CreateTable(schema.TableInit{Name: relation.relname, Dialect: "postgres"})
	table.Orm = model.SchemaOrmSQL
	table.Modelless = true
	return resolvedTable{table: table}
}

var dbNameIndexes = rule.NewKey[map[*model.SchemaTable]map[string]string]("R-perf-orm-prisma.dbNameIndexes")

func dbNameIndex(context *rule.Context, table *model.SchemaTable) map[string]string {
	indexes := dbNameIndexes.InProgram(context.Program, func() map[*model.SchemaTable]map[string]string {
		return make(map[*model.SchemaTable]map[string]string)
	})
	if known := indexes[table]; known != nil {
		return known
	}
	created := make(map[string]string)
	for _, column := range table.Columns.Values() {
		created[column.DbName] = column.Name
	}
	indexes[table] = created
	return created
}

func lastFieldName(reference model.PgStatementNode) string {
	return pgLastName(pgList(pgNode(reference, "ColumnRef")["fields"]))
}

func pgLastName(fields []model.PgStatementNode) string {
	if len(fields) == 0 {
		return ""
	}
	name, _ := pgNode(fields[len(fields)-1], "String")["sval"].(string)
	return name
}

func columnOf(reference model.PgStatementNode, context rawContext) string {
	fields := pgList(pgNode(reference, "ColumnRef")["fields"])
	if len(fields) == 0 {
		return ""
	}
	names := make([]*string, len(fields))
	for i, field := range fields {
		if name, found := pgNode(field, "String")["sval"].(string); found {
			names[i] = &name
		}
	}
	if !schema.AllDefined(names) || (len(names) == 2 && !context.qualifiers[*names[0]]) || len(names) > 2 {
		return ""
	}
	dbName := *names[len(names)-1]
	if context.byDbName == nil {
		return dbName
	}
	return context.byDbName[dbName]
}

func isValue(node model.PgStatementNode) bool {
	if cast := pgNode(node, "TypeCast"); cast != nil {
		return isValue(pgNode(cast, "arg"))
	}
	return node["A_Const"] != nil || node["ParamRef"] != nil
}

// lower(email) or created_at::date around a plain column.
func expressionOf(node model.PgStatementNode, context rawContext) *rawCondition {
	if call := pgNode(node, "FuncCall"); call != nil {
		name := jskit.ToLowerCase(pgLastName(pgList(call["funcname"])))
		switch name {
		case "lower", "upper", "date", "coalesce", "trim":
		default:
			return nil
		}
		arguments := pgList(call["args"])
		if len(arguments) != 1 {
			return nil
		}
		column := columnOf(arguments[0], context)
		if column == "" {
			return nil
		}
		return &rawCondition{column: column, expression: name + "(" + lastFieldName(arguments[0]) + ")"}
	}
	cast := pgNode(node, "TypeCast")
	argument := pgNode(cast, "arg")
	if argument["ColumnRef"] != nil {
		column := columnOf(argument, context)
		typeName := pgLastName(pgList(pgNode(cast, "typeName")["names"]))
		if column != "" && typeName != "" {
			return &rawCondition{column: column, expression: lastFieldName(argument) + "::" + typeName}
		}
	}
	return nil
}

// The leftmost literal of a '%' || $1 || '%' chain, or the literal itself.
func patternStart(node model.PgStatementNode) (string, bool) {
	if constant := pgNode(node, "A_Const"); constant != nil {
		value, present := pgNode(constant, "sval")["sval"].(string)
		return value, present
	}
	concatenation := pgNode(node, "A_Expr")
	if concatenation["kind"] == "AEXPR_OP" && pgOperator(concatenation) == "||" {
		return patternStart(pgNode(concatenation, "lexpr"))
	}
	return "", false
}

func addCondition(site *model.QuerySite, context rawContext, condition rawCondition) {
	site.Conditions = append(site.Conditions, model.QueryCondition{
		ColumnReference: model.ColumnReference{Table: context.table, Column: condition.column},
		Node:            site.Node, Kind: condition.kind, Operator: condition.operator, Insensitive: condition.insensitive, Expression: condition.expression,
	})
}

var rawLeadingWildcard = jsre.MustCompile(`^[%_]`, "")

func readPattern(site *model.QuerySite, context rawContext, expression model.PgStatementNode) {
	column := columnOf(pgNode(expression, "lexpr"), context)
	start, defined := patternStart(pgNode(expression, "rexpr"))
	negated := strings.HasPrefix(pgOperator(expression), "!")
	if column == "" || !defined || negated {
		site.Uncertain = true
		return
	}
	condition := rawCondition{column: column, kind: model.ConditionKindOther, operator: "LIKE", insensitive: expression["kind"] == "AEXPR_ILIKE"}
	if rawLeadingWildcard.Test(start) {
		condition.kind = model.ConditionKindPattern
	}
	if condition.insensitive {
		condition.operator = "ILIKE"
	}
	if strings.HasPrefix(start, "_") {
		condition.expression = "_"
	}
	addCondition(site, context, condition)
}

func readComparison(site *model.QuerySite, context rawContext, expression model.PgStatementNode) {
	var kind model.ConditionKind
	switch pgOperator(expression) {
	case "=":
		kind = model.ConditionKindEq
	case "<", ">", "<=", ">=":
		kind = model.ConditionKindRange
	}
	subject, value := pgNode(expression, "lexpr"), pgNode(expression, "rexpr")
	if isValue(subject) {
		subject, value = value, subject
	}
	if !isValue(value) {
		site.Uncertain = true
		return
	}
	if column := columnOf(subject, context); column != "" {
		if kind == "" {
			kind = model.ConditionKindOther
		}
		addCondition(site, context, rawCondition{column: column, kind: kind})
		return
	}
	if kind != "" {
		if wrapped := expressionOf(subject, context); wrapped != nil {
			wrapped.kind = model.ConditionKindExpression
			addCondition(site, context, *wrapped)
			return
		}
	}
	site.Uncertain = true
}

func isEqualsOperator(expression model.PgStatementNode) bool {
	return pgOperator(expression) == "="
}

func readConjunct(site *model.QuerySite, context rawContext, node model.PgStatementNode) {
	if boolean := pgNode(node, "BoolExpr"); boolean["boolop"] == "AND_EXPR" {
		for _, argument := range pgList(boolean["args"]) {
			readConjunct(site, context, argument)
		}
		return
	}
	expression := pgNode(node, "A_Expr")
	nullTest := pgNode(node, "NullTest")
	switch {
	case nullTest != nil:
		column := columnOf(pgNode(nullTest, "arg"), context)
		if column == "" {
			site.Uncertain = true
			return
		}
		kind := model.ConditionKindOther
		if nullTest["nulltesttype"] == "IS_NULL" {
			kind = model.ConditionKindNull
		}
		addCondition(site, context, rawCondition{column: column, kind: kind})
	case expression["kind"] == "AEXPR_LIKE" || expression["kind"] == "AEXPR_ILIKE":
		readPattern(site, context, expression)
	case expression["kind"] == "AEXPR_IN" && isEqualsOperator(expression):
		if column := columnOf(pgNode(expression, "lexpr"), context); column != "" {
			addCondition(site, context, rawCondition{column: column, kind: model.ConditionKindIn})
		} else {
			site.Uncertain = true
		}
	case expression["kind"] == "AEXPR_OP":
		readComparison(site, context, expression)
	default:
		site.Uncertain = true
	}
}

func readOrder(site *model.QuerySite, context rawContext, sort []model.PgStatementNode) []model.QueryOrderEntry {
	order := []model.QueryOrderEntry{}
	for _, item := range sort {
		column := columnOf(pgNode(item, "SortBy", "node"), context)
		if column == "" {
			return nil
		}
		order = append(order, model.QueryOrderEntry{ColumnReference: model.ColumnReference{Table: context.table, Column: column}, Node: site.Node})
	}
	return order
}

var rawSQLStart = jsre.MustCompile(`^\s*(?:(?:select|update|delete)\b|--|\/\*)`, "i")

func rawSqlSite(call *ast.Node, context *rule.Context) *model.QuerySite {
	tagged := ast.IsTaggedTemplateExpression(call)
	var access, argument *ast.Node
	if tagged {
		access = tsx.Unreparse(call.AsTaggedTemplateExpression().Tag)
		argument = call.AsTaggedTemplateExpression().Template
	} else {
		access = tsx.Unreparse(call.Expression())
		if arguments := tsx.Arguments(call); len(arguments) != 0 {
			argument = tsx.Unreparse(arguments[0])
		}
	}
	if !ast.IsPropertyAccessExpression(access) {
		return nil
	}
	name := access.Name().Text()
	packages, known := rawMethods(name)
	if (tagged && name != "$queryRaw" && name != "$executeRaw") || (!tagged && !known) {
		return nil
	}
	var text string
	if tagged && ast.IsTemplateExpression(argument) {
		template := argument.AsTemplateExpression()
		var builder strings.Builder
		builder.WriteString(template.Head.Text())
		for index, span := range template.TemplateSpans.Nodes {
			builder.WriteString("$" + jskit.NumberToString(float64(index+1)) + span.AsTemplateSpan().Literal.Text())
		}
		text = builder.String()
	} else {
		text, _ = perfanalysis.StringValue(argument)
	}
	if text == "" || !rawSQLStart.Test(text) {
		return nil
	}
	fileSystem := prismaFileSystem(context)
	root := schema.ProjectRootOf(fileSystem, rootFile(access, context.Checker))
	if rawDialect(fileSystem, access, packages, root, context.Checker) != "postgres" {
		return nil
	}
	parts := statementParts(parse(context, text))
	if parts == nil {
		return nil
	}
	resolved := resolveTable(context, parts.relation, root)
	if resolved.table.Root == "" {
		resolved.table.Root = root
	}
	qualifiers := map[string]bool{}
	if parts.relation.relname != "" {
		qualifiers[parts.relation.relname] = true
	}
	if alias, _ := parts.relation.alias["aliasname"].(string); alias != "" {
		qualifiers[alias] = true
	}
	raw := rawContext{resolvedTable: resolved, qualifiers: qualifiers}
	site := &model.QuerySite{Orm: resolved.table.Orm, Node: argument, Conditions: []model.QueryCondition{}, Limited: parts.limited}
	if parts.where != nil {
		readConjunct(site, raw, parts.where)
	}
	if parts.sort != nil {
		order := readOrder(site, raw, parts.sort)
		site.Order = model.QueryOrder{Seen: true, Unreadable: order == nil, Entries: order}
	}
	return site
}
