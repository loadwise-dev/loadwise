package ormprisma

import (
	"encoding/json"
	"testing"

	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/schema"
)

func TestSupportedPrismaDialects(t *testing.T) {
	for dialect, expected := range map[string]bool{"postgres": true, "mysql": true, "sqlite": false, "mongo": false, "postgresql": false} {
		if SupportsPrismaQueries(&model.SchemaTable{Dialect: dialect}) != expected {
			t.Errorf("unexpected support for %q", dialect)
		}
	}
}

func TestPrismaConditionAndSortOrder(t *testing.T) {
	table := schema.CreateTable(schema.TableInit{Name: "User"})
	for _, name := range []string{"email", "id"} {
		table.Columns.Set(name, &model.SchemaColumn{Name: name})
	}
	where := parseExistenceExpression("({AND: [{email: {equals: 'a', contains: 'b', mode: 'insensitive', equals: 'c'}}, {id: {gte: 0, lt: 9}}]})")
	site := &model.QuerySite{}
	prismaWhere(site, table, where, nil)
	conditions := site.Conditions
	if site.Uncertain || len(conditions) != 4 || conditions[0].Kind != "expression" || conditions[0].Operator != "insensitive" ||
		conditions[1].Operator != "contains" || !conditions[1].Insensitive || conditions[2].Column != "id" || conditions[3].Kind != "range" {
		t.Fatalf("unexpected Prisma conditions: %+v", site)
	}
	prismaWhere(site, table, parseExistenceExpression("({OR: []})"), nil)
	if !site.Uncertain {
		t.Fatal("unmodeled OR was treated as certain")
	}
	order := prismaOrder(table, parseExistenceExpression("[{email: 'asc'}, {id: {sort: 'desc'}}]"))
	if len(order) != 2 || order[0].Column != "email" || order[1].Column != "id" {
		t.Fatalf("unexpected order: %+v", order)
	}
	if prismaOrder(table, parseExistenceExpression("[]")) == nil || prismaOrder(table, parseExistenceExpression("[{email: 'asc', id: 'desc'}]")) != nil {
		t.Fatal("empty and unreadable ordering must remain distinct")
	}
}

func TestRawStatementParts(t *testing.T) {
	for _, test := range []struct {
		statement string
		accepted  bool
		limited   bool
	}{
		{`{"SelectStmt":{"op":"SETOP_NONE","fromClause":[{"RangeVar":{"relname":"users"}}],"limitCount":{}}}`, true, true},
		{`{"SelectStmt":{"op":"SETOP_UNION","fromClause":[{"RangeVar":{"relname":"users"}}]}}`, false, false},
		{`{"SelectStmt":{"op":"SETOP_NONE","fromClause":[{"RangeVar":{"relname":"users"}},{"RangeVar":{"relname":"other"}}]}}`, false, false},
		{`{"UpdateStmt":{"relation":{"relname":"users"}}}`, true, false},
		{`{"DeleteStmt":{"relation":{"relname":"users"},"usingClause":[{}]}}`, false, false},
	} {
		var statement model.PgStatementNode
		if err := json.Unmarshal([]byte(test.statement), &statement); err != nil {
			t.Fatal(err)
		}
		parts := statementParts(statement)
		if (parts != nil) != test.accepted || (parts != nil && (parts.relation.relname != "users" || parts.limited != test.limited)) {
			t.Errorf("unexpected statement parts for %s: %+v", test.statement, parts)
		}
	}
}

func rawTestName(name string) model.PgStatementNode {
	return model.PgStatementNode{"String": model.PgStatementNode{"sval": name}}
}

func rawTestColumn(names ...string) model.PgStatementNode {
	fields := []model.PgStatementNode{}
	for _, name := range names {
		fields = append(fields, rawTestName(name))
	}
	return model.PgStatementNode{"ColumnRef": model.PgStatementNode{"fields": fields}}
}

func rawTestExpression(kind, operator string, left, right model.PgStatementNode) model.PgStatementNode {
	return model.PgStatementNode{"A_Expr": model.PgStatementNode{
		"kind": kind, "name": []model.PgStatementNode{rawTestName(operator)}, "lexpr": left, "rexpr": right,
	}}
}

func TestRawSQLColumnMappingAndOrder(t *testing.T) {
	context := &rule.Context{Program: &rule.Program{}}
	table := schema.CreateTable(schema.TableInit{Name: "user"})
	table.Columns.Set("alias", &model.SchemaColumn{Name: "alias", DbName: "id"})
	table.Columns.Set("id", &model.SchemaColumn{Name: "id", DbName: "id"})
	table.Columns.Set("email", &model.SchemaColumn{Name: "email", DbName: "user_email"})
	raw := rawContext{resolvedTable: resolvedTable{table: table, byDbName: dbNameIndex(context, table)}, qualifiers: map[string]bool{"u": true}}
	if columnOf(rawTestColumn("id"), raw) != "id" || columnOf(rawTestColumn("u", "user_email"), raw) != "email" {
		t.Fatal("database names must map to the last model field in declaration order")
	}
	for _, column := range []model.PgStatementNode{rawTestColumn("wrong", "id"), rawTestColumn("u", "email"), rawTestColumn("public", "u", "id")} {
		if columnOf(column, raw) != "" {
			t.Fatalf("unexpected resolution for %v", column)
		}
	}
	site := &model.QuerySite{}
	sort := []model.PgStatementNode{}
	for _, name := range []string{"user_email", "id", "missing"} {
		sort = append(sort, model.PgStatementNode{"SortBy": model.PgStatementNode{"node": rawTestColumn(name)}})
	}
	order := readOrder(site, raw, sort[:2])
	if len(order) != 2 || order[0].Column != "email" || order[1].Column != "id" || readOrder(site, raw, sort) != nil || readOrder(site, raw, nil) == nil {
		t.Fatalf("unexpected order: %+v", order)
	}
}

func TestRawSQLConjuncts(t *testing.T) {
	column := rawTestColumn("user_email")
	parameter := model.PgStatementNode{"ParamRef": model.PgStatementNode{}}
	function := model.PgStatementNode{"FuncCall": model.PgStatementNode{
		"funcname": []model.PgStatementNode{rawTestName("pg_catalog"), rawTestName("LoWeR")}, "args": []model.PgStatementNode{column},
	}}
	cast := model.PgStatementNode{"TypeCast": model.PgStatementNode{
		"arg": column, "typeName": model.PgStatementNode{"names": []model.PgStatementNode{rawTestName("date")}},
	}}
	literal := func(value string) model.PgStatementNode {
		return model.PgStatementNode{"A_Const": model.PgStatementNode{"sval": model.PgStatementNode{"sval": value}}}
	}
	chain := rawTestExpression("AEXPR_OP", "||", literal("_"), parameter)
	conjuncts := []model.PgStatementNode{
		rawTestExpression("AEXPR_OP", "=", parameter, function),
		rawTestExpression("AEXPR_OP", "<=", cast, parameter),
		rawTestExpression("AEXPR_ILIKE", "~~*", column, chain),
		rawTestExpression("AEXPR_LIKE", "~~", column, literal("")),
		rawTestExpression("AEXPR_IN", "=", column, parameter),
		rawTestExpression("AEXPR_LIKE", "!~~", column, literal("%")),
	}
	site := &model.QuerySite{}
	readConjunct(site, rawContext{}, model.PgStatementNode{"BoolExpr": model.PgStatementNode{"boolop": "AND_EXPR", "args": conjuncts}})
	conditions := site.Conditions
	if !site.Uncertain || len(conditions) != 5 || conditions[0].Expression != "lower(user_email)" || conditions[1].Expression != "user_email::date" ||
		conditions[2].Operator != "ILIKE" || !conditions[2].Insensitive || conditions[2].Kind != "pattern" || conditions[2].Expression != "_" ||
		conditions[3].Kind != "other" || conditions[4].Kind != "in" {
		t.Fatalf("unexpected raw SQL site: %+v", site)
	}
}
