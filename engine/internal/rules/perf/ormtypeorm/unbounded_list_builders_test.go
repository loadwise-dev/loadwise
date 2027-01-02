package ormtypeorm

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestBuilderSqlBounds(t *testing.T) {
	for _, example := range []struct {
		sql     string
		dialect SqlDialect
		want    bool
	}{
		{"SELECT now()", "", false},
		{"SELECT id FROM people WHERE id = $1 UNION ALL SELECT id FROM staff", "", true},
		{"SELECT id FROM people UNION DISTINCT SELECT id FROM staff WHERE id = $1", "", true},
		{"SELECT count(*) FROM people UNION SELECT id FROM staff", "", true},
		{"SELECT id FROM people WHERE id = ? UNION SELECT id FROM staff WHERE id = ?", "", false},
		{"SELECT id FROM people WHERE id = ? UNION SELECT id FROM staff LIMIT 3", "", false},
		{"SELECT 1 UNION ALL (SELECT id FROM staff)", "", true},
		{"SELECT 1 UNION ALL ((SELECT id FROM staff))", "", true},
		{"SELECT 1 UNION ALL ((SELECT id FROM staff LIMIT 1))", "", false},
		{"((SELECT id FROM staff) UNION ALL (SELECT id FROM people LIMIT 1))", "", true},
		{"((SELECT id FROM staff LIMIT 1) UNION ALL (SELECT id FROM people LIMIT 1))", "", false},
		{"(SELECT id FROM people LIMIT 1) UNION ALL SELECT id FROM staff", "", true},
		{"(SELECT id FROM people LIMIT 1) UNION ALL (SELECT id FROM staff LIMIT 1)", "", false},
		{"SELECT id FROM (SELECT id FROM people WHERE id = ? UNION SELECT id FROM staff) users", "", true},
		{"SELECT id FROM (SELECT id FROM people UNION SELECT id FROM staff) users LIMIT 4", "", false},
		{"SELECT * FROM (SELECT id FROM people WHERE id = ? UNION SELECT id FROM staff WHERE id = ?) users", "", false},
		{"SELECT * FROM (SELECT id FROM people LIMIT 4) users UNION SELECT id FROM staff", "", true},
		{"WITH team AS (SELECT id FROM people WHERE id = ? UNION SELECT id FROM staff) SELECT * FROM team", "", true},
		{"SELECT id FROM people UNION ALL SELECT id FROM staff WHERE id = ? LIMIT ALL", "", true},
		{"SELECT id FROM people WHERE id IN (SELECT id FROM staff LIMIT 3) UNION SELECT 1", "", false},
		{"WITH ids AS (SELECT id FROM staff LIMIT 3) SELECT id FROM ids UNION SELECT 1", "", false},
		{"SELECT id FROM people WHERE EXISTS (SELECT 1 UNION SELECT id FROM staff WHERE id = ?)", "", true},
		{`SELECT "union" FROM people WHERE id = ?`, "", false},
		{"SELECT count(*) OVER() FROM people", "", true},
		{"SELECT id, sum(coalesce(amount, 0)) OVER active FROM orders WINDOW active AS ()", "", true},
		{"SELECT count(*) FILTER (WHERE active) OVER (PARTITION BY team) FROM people", "", true},
		{"SELECT count(*) FILTER (WHERE id = ?) OVER () FROM people", "", true},
		{"SELECT count(*) FILTER (WHERE active) OVER () FROM people WHERE id = ?", "", false},
		{"SELECT count(*) OVER(), max(score) OVER () FROM people", "", true},
		{"SELECT count(*) FILTER (WHERE active) FROM people", "", false},
		{"SELECT count(*) OVER(), sum(amount) FROM orders", "", false},
		{"SELECT sum(count(*)) OVER () FROM people", "", false},
		{"SELECT max((SELECT count(*) FROM staff)) OVER () FROM people", "", true},
		{"SELECT bool_and(active) FROM people", SqlDialectPostgres, false},
		{"SELECT bool_or(active) FILTER (WHERE enabled) FROM people", SqlDialectPostgres, false},
		{"SELECT every(active) OVER () FROM people", SqlDialectPostgres, true},
		{"SELECT bool_and(active) FROM people", SqlDialectSqlite, true},
		{"SELECT max(score, 0) FROM people", SqlDialectSqlite, true},
		{"SELECT Min (score, 10, 20) FROM people LIMIT 1", SqlDialectSqlite, false},
		{"SELECT Min (score, 10, 20), MAX(score, 1) FROM people", SqlDialectSqlite, true},
		{"SELECT max(coalesce(score, 0)) FROM people", SqlDialectSqlite, false},
		{"SELECT max(sum(score), 0) FROM people", SqlDialectSqlite, false},
		{"SELECT max(min(score, 1), 0) FROM people", SqlDialectSqlite, true},
		{"SELECT sum(max(score, 0)) OVER () FROM people", SqlDialectSqlite, true},
		{"SELECT max(score, (SELECT min(score) FROM staff)) FROM people", SqlDialectSqlite, true},
		{"SELECT count(*) OVER() FROM people GROUP BY team", "", false},
		{"SELECT count(*) OVER() FROM people WHERE id = ?", "", false},
		{"SELECT count(*) OVER() FROM people LIMIT 4", "", false},
		{"SELECT 'LIMIT 1' FROM people /* count(*) */", "", true},
		{"SELECT * FROM people WHERE tenant = $1 AND \"p\".\"id\" = $2 ORDER BY name", "", false},
		{"SELECT * FROM people WHERE tenant = $1 AND id = $2 OR active", "", true},
		{"SELECT * FROM people WHERE id = ? OR active", "", true},
		{"SELECT * FROM people WHERE active OR id = ?", "", true},
		{"SELECT * FROM people WHERE id = ? OR id = ?", "", false},
		{"SELECT * FROM people WHERE (id = ? AND active) OR (id = ? AND NOT active)", "", false},
		{"SELECT * FROM people WHERE id = ? AND (active OR archived)", "", false},
		{"SELECT * FROM people WHERE id = ? OR active LIMIT 5", "", false},
		{"SELECT * FROM people WHERE NOT (active AND id = ?)", "", true},
		{"SELECT * FROM people LIMIT ALL", SqlDialectPostgres, true},
		{"SELECT * FROM people LIMIT NULL OFFSET 3", SqlDialectPostgres, true},
		{"SELECT * FROM people WHERE id = $1 LIMIT ALL", SqlDialectPostgres, false},
		{"SELECT * FROM (SELECT * FROM people LIMIT ALL) p LIMIT 4", SqlDialectPostgres, false},
		{"SELECT * FROM (SELECT * FROM people LIMIT 2) p LIMIT ALL", SqlDialectPostgres, false},
		{"SELECT * FROM people LIMIT -1", SqlDialectSqlite, true},
		{"SELECT * FROM people LIMIT -2 OFFSET 5", SqlDialectSqlite, true},
		{"SELECT * FROM people LIMIT -1, 5", SqlDialectSqlite, false},
		{"SELECT * FROM people LIMIT 5, -1", SqlDialectSqlite, true},
		{"SELECT * FROM people LIMIT -0", SqlDialectSqlite, false},
		{"SELECT * FROM people LIMIT ?", SqlDialectSqlite, false},
		{"SELECT * FROM people LIMIT -1", SqlDialectMysql, false},
		{"SELECT * FROM people WHERE id IN (SELECT id FROM ids LIMIT 5)", "", false},
		{"SELECT * FROM people WHERE id IN (SELECT id FROM ids LIMIT 5) OR active", "", true},
		{"SELECT * FROM people WHERE EXISTS (SELECT 1 FROM ids LIMIT 5)", "", true},
		{"SELECT * FROM (SELECT * FROM people FETCH FIRST 1 ROW ONLY) p", "", false},
		{"WITH s AS (SELECT * FROM people LIMIT 2) SELECT * FROM other", "", true},
		{"WITH RECURSIVE s AS (SELECT * FROM s) SELECT * FROM s", "", true},
		{"WITH a AS (SELECT * FROM people LIMIT 2),\u00a0b AS (SELECT * FROM a) SELECT * FROM b", "", false},
		{"WITH a AS (SELECT * FROM people), A AS (SELECT * FROM others) SELECT * FROM a", "", false},
		{`WITH "Users" AS (SELECT * FROM people LIMIT 1) SELECT * FROM users`, SqlDialectPostgres, true},
		{`WITH "Users" AS (SELECT * FROM people LIMIT 1) SELECT * FROM users`, SqlDialectSqlite, false},
		{"WITH `Users` AS (SELECT * FROM people LIMIT 1) SELECT * FROM users", SqlDialectMysql, false},
	} {
		if got := IsUnboundedSelect(example.sql, example.dialect); got != example.want {
			t.Errorf("IsUnboundedSelect(%q, %q) = %v, want %v", example.sql, example.dialect, got, example.want)
		}
	}
}

func TestBuilderMongoLimits(t *testing.T) {
	const path = "/repo/limits.ts"
	const source = `
		declare const mayBeZero: 0 | 5;
		declare const optional: undefined | 5;
		const zero: number = 0;
		query(0, -1, 1, mayBeZero, optional, zero, {limit: 0, limit: 2}, {limit: optional},
			{["limit"]: 4}, {[unknown]: 4}, {limit: 0, [unknown]: 4}, {[unknown]: 4, limit: 0},
			{["sort"]: 4}, {limit: 3, ["limit"]: 0});
	`
	fileSystem := vfstest.FromMap(map[string]string{path: source}, true)
	host := compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil)
	options := tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue, StrictNullChecks: core.TSTrue}, []string{path}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: options, Host: host, SingleThreaded: core.TSTrue})
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	call := program.GetSourceFile(path).Statements.Nodes[3].Expression()
	for index, want := range []bool{true, false, false, true, false, true} {
		if got := hasUnboundedMongoLimit(astkit.Argument(call, index), typeChecker, false); got != want {
			t.Errorf("argument %d unbounded = %v, want %v", index, got, want)
		}
	}
	const firstOption = 6
	for index, want := range []bool{false, true, false, false, false, true, true, true} {
		options := astkit.Argument(call, firstOption+index)
		if got := lacksMongoLimit(options, typeChecker); got != want {
			t.Errorf("option %d lacks a limit = %v, want %v", index, got, want)
		}
	}
}

func TestBuilderSqlWorkBudget(t *testing.T) {
	for _, depth := range []int{sqlWorkBudget - 1, sqlWorkBudget} {
		query := strings.Repeat("SELECT * FROM t WHERE id IN (", depth) + "SELECT id FROM t" + strings.Repeat(")", depth)
		if got := IsUnboundedSelect(query, SqlDialectPostgres); got != (depth < sqlWorkBudget) {
			t.Errorf("depth %d returned unbounded = %v", depth, got)
		}
	}
}

func builderTestExpression(source string) *ast.Node {
	const name = "/builder.ts"
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, source, core.ScriptKindTS)
	return file.Statements.Nodes[0].Expression()
}

func TestBuilderIdListOrder(t *testing.T) {
	for _, example := range []struct {
		chain                       string
		skip                        bool
		intersections, alternatives []string
	}{
		{"q.where('u.ID', '=', first)", true, nil, nil},
		{"q.whereIn('id', [a,b])", true, nil, nil},
		{"q.whereIn('id', ids).orWhere('team', active)", false, nil, nil},
		{"q.whereIn('id', first).andWhere('ID', 'IN', second).orWhereIn('id', third)", false, []string{"second", "first"}, []string{"third"}},
		{"q.whereIn('id', first).orWhereIn('id', second).orWhereIn('id', third)", false, nil, []string{"first", "third", "second"}},
		{"q.whereIn('id', first).orWhereIn('id', second).whereIn('id', third)", true, nil, nil},
		{"q.where({id}).orWhereIn('id', values)", false, nil, []string{"values"}},
	} {
		call := builderTestExpression(example.chain)
		steps, _ := builderChain(call)
		query := builderQuery("query", call, call.Expression().Name(), steps)
		if (query == nil) != example.skip {
			t.Errorf("%s: got skip = %v", example.chain, query == nil)
			continue
		}
		if query == nil {
			continue
		}
		names := func(nodes []*ast.Node) []string {
			var result []string
			for _, node := range nodes {
				result = append(result, node.Text())
			}
			return result
		}
		if !slices.Equal(names(query.IntersectingIdLists), example.intersections) ||
			!slices.Equal(names(query.AlternativeIdLists), example.alternatives) || query.IdList != nil {
			t.Errorf("%s: unexpected ID lists, intersections %v, alternatives %v", example.chain, names(query.IntersectingIdLists), names(query.AlternativeIdLists))
		}
	}
}

func TestBuilderMongoIdFilter(t *testing.T) {
	for _, example := range []struct {
		source string
		pinned bool
		list   string
	}{
		{"{_id: {$gt: min}}", false, ""},
		{"{_id: {$in: [first,second]}}", true, ""},
		{"{_id: {$in: [...ids]}}", true, "[...ids]"},
		{"{_id: {$in: ids, $eq: value}}", true, ""},
		{"{_id: {$in: ids}, ...rest}", true, ""},
		{"{_id: {$gt: min}, _id: {$in: first, $in: second}}", false, "second"},
	} {
		filter := builderTestExpression("(" + example.source + ")")
		list := mongoIdList(filter)
		text := ""
		if list != nil {
			text = tsx.Text(ast.GetSourceFileOfNode(list), list)
		}
		if filtersById(filter) != example.pinned || text != example.list {
			t.Errorf("%s: filtersById = %v, list = %q", example.source, filtersById(filter), text)
		}
	}
}
