package requestsequelize

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func parseExpression(source string) *ast.Node {
	const fileName = "/chain.ts"
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: fileName}, source, core.ScriptKindTS)
	return file.Statements.Nodes[0].Expression()
}

// chainSteps lists the property-access calls of a method chain, innermost first, as builderChain builds them.
func chainSteps(top *ast.Node) []chainStep {
	steps := []chainStep{}
	for current := top; ast.IsCallExpression(current) && ast.IsPropertyAccessExpression(current.Expression()); {
		callee := current.Expression()
		steps = append([]chainStep{{call: current, name: callee.Name().Text()}}, steps...)
		current = callee.Expression()
	}
	return steps
}

func TestStarProjectionText(t *testing.T) {
	for _, test := range []struct {
		source string
		text   string
		found  bool
	}{
		{"f('*')", "*", true},
		{"f(' users.* ')", "users.*", true},
		{"f('$a.b.*')", "", false},
		{"f('id')", "", false},
		{"f(['id', 'u$1.*'])", "u$1.*", true},
		{"f([, `*`])", "*", true},
		{"f(('*' as string))", "*", true},
		{"f(x)", "", false},
	} {
		argument := parseExpression(test.source).AsCallExpression().Arguments.Nodes[0]
		text, found := starProjectionText(argument)
		if text != test.text || found != test.found {
			t.Errorf("%s: got (%q, %v), want (%q, %v)", test.source, text, found, test.text, test.found)
		}
	}
}

func TestKnexProjection(t *testing.T) {
	for _, test := range []struct {
		source  string
		kind    knexProjectionKind
		cleared bool
		form    string
	}{
		{"knex('t').where(a)", knexProjectionNone, false, ""},
		{"knex('t').select('id').where(a)", knexProjectionColumns, false, ""},
		{"knex('t').select().where(a)", knexProjectionNone, false, ""},
		{"knex('t').select('id').select('*')", knexProjectionStar, false, ".select('*')"},
		{"knex('t').select('*').select('id')", knexProjectionStar, false, ".select('*')"},
		{"knex('t').columns(['u.*']).first()", knexProjectionStar, false, ".columns('u.*')"},
		{"knex('t').select('*').clearSelect()", knexProjectionNone, true, ""},
		{"knex('t').select('*').clearSelect().select('id')", knexProjectionColumns, true, ""},
		{"knex('t').select('*').clear().distinct('*')", knexProjectionStar, true, ".distinct('*')"},
	} {
		steps := chainSteps(parseExpression(test.source))
		projection := knexProjectionOf(steps, nil)
		if projection.kind != test.kind || projection.cleared != test.cleared {
			t.Errorf("%s: got (%s, %v), want (%s, %v)", test.source, projection.kind, projection.cleared, test.kind, test.cleared)
		}
		if projection.kind == knexProjectionStar {
			if form := starProjectionForm(*projection.star); form != test.form {
				t.Errorf("%s: form %q, want %q", test.source, form, test.form)
			}
		}
	}
}

func TestDirectBuilder(t *testing.T) {
	for _, test := range []struct {
		source        string
		withSetOps    bool
		root          string
		steps         string
		hasSetOperate bool
	}{
		{"db.select().from(t).where(x)", false, "select", "where,from", false},
		{"(db.update(t)).set({ a: 1 }).where(x).returning()", false, "update", "returning,where,set", false},
		{"db.select().from(a).union(db.select().from(b))", false, "", "", false},
		{"db.select().from(a).union(b).limit(1)", true, "select", "limit,union,from", true},
		{"db.query.users.findMany({}).execute()", false, "findMany", "execute", false},
		{"other.select().from(a).where(x).foo()", false, "", "", false},
		{"db.where(x)", false, "", "", false},
	} {
		query := directBuilder(parseExpression(test.source), test.withSetOps)
		if test.root == "" {
			if query != nil {
				t.Errorf("%s: expected no query", test.source)
			}
			continue
		}
		if query == nil {
			t.Errorf("%s: expected a query", test.source)
			continue
		}
		names := make([]string, 0, len(query.Steps))
		for _, step := range query.Steps {
			names = append(names, step.Name)
		}
		if query.Root.Text() != test.root || strings.Join(names, ",") != test.steps || query.HasSetOperation != test.hasSetOperate {
			t.Errorf("%s: got (%s, %v, %v), want (%s, %s, %v)", test.source, query.Root.Text(), names, query.HasSetOperation, test.root, test.steps, test.hasSetOperate)
		}
	}
}

func TestIsExecutableChain(t *testing.T) {
	for _, test := range []struct {
		source     string
		explicit   bool
		awaited    bool
		executable bool
	}{
		{"db.select().where(x)", false, true, false},
		{"db.select().from(t)", false, true, true},
		{"db.select().from(t)", false, false, false},
		{"db.select().from(t).execute()", true, false, true},
		{"db.update(t).where(x)", false, true, false},
		{"db.update(t).set(v)", false, true, true},
		{"db.insert(t).values(v)", false, true, true},
		{"db.insert(t)", false, true, false},
		{"db.delete(t).prepare('n')", true, true, false},
		{"db.delete(t).prepare('n').where(x)", true, true, true},
	} {
		query := directBuilder(parseExpression(test.source), false)
		if query == nil {
			t.Fatalf("%s: expected a query", test.source)
		}
		if got := isExecutableChain(query, test.explicit, test.awaited); got != test.executable {
			t.Errorf("%s: got %v, want %v", test.source, got, test.executable)
		}
	}
}

func TestDrizzleFilePattern(t *testing.T) {
	for _, test := range []struct {
		path   string
		module string
		file   string
		ok     bool
	}{
		{"/p/node_modules/drizzle-orm/pg-core/db.d.ts", "pg-core", "db", true},
		{"/p/node_modules/drizzle-orm/pg-core/query-builders/select.d.mts", "pg-core", "query-builders/select", true},
		{"/p/node_modules/drizzle-orm/mysql-core/session.d.cts", "mysql-core", "session", true},
		{"/p/node_modules/drizzle-orm/pg-core/query-builders/a/b.d.ts", "pg-core", "query-builders/a/b", true},
		{"/p/node_modules/drizzle-orm/pg-core/async/db.d.ts", "pg-core", "async/db", true},
		{"/p/node_modules/drizzle-orm/sql/db.d.ts", "", "", false},
		{"/p/node_modules/drizzle-orm/pg-core/db.ts", "", "", false},
		{"/p/node_modules/drizzle-orm/pg-core/db.d.ts.map", "", "", false},
	} {
		match := drizzleFile.Exec(test.path)
		if (match != nil) != test.ok {
			t.Errorf("%s: matched %v, want %v", test.path, match != nil, test.ok)
			continue
		}
		if match == nil {
			continue
		}
		module, _ := match.Group(1)
		file, _ := match.Group(2)
		if module != test.module || file != test.file {
			t.Errorf("%s: got (%s, %s), want (%s, %s)", test.path, module, file, test.module, test.file)
		}
	}
}

func TestBatchedRawReadPatterns(t *testing.T) {
	for _, test := range []struct {
		prefix string
		suffix string
		match  bool
	}{
		{"select * from t where id = ANY (", ")", true},
		{"select * from t where id in(\n", " ) order by 1", true},
		{"select * from t where id = any(  ", ")", true},
		{"select * from t where id = ", ")", false},
		{"select * from t where id IN (", ", 1)", false},
		{"select min( ", ")", false},
	} {
		got := batchedPrefix.Test(test.prefix) && batchedSuffix.Test(test.suffix)
		if got != test.match {
			t.Errorf("%q + %q: got %v, want %v", test.prefix, test.suffix, got, test.match)
		}
	}
}

func TestUnfilteredWriteMessageWithoutSetStep(t *testing.T) {
	deleteQuery := directBuilder(parseExpression("db.delete(t)"), false)
	if message := unfilteredWriteMessage(deleteQuery, nil); message != unfilteredMutationMessage {
		t.Errorf("delete: got %q", message)
	}
	updateQuery := directBuilder(parseExpression("db.update(t).set({ a: 1, b: 2 })"), false)
	if message := unfilteredWriteMessage(updateQuery, nil); message != unfilteredMutationMessage {
		t.Errorf("two fields: got %q", message)
	}
	nonBoolean := directBuilder(parseExpression("db.update(t).set({ a: 1 })"), false)
	if message := unfilteredWriteMessage(nonBoolean, nil); message != unfilteredMutationMessage {
		t.Errorf("non boolean: got %q", message)
	}
	boolean := directBuilder(parseExpression("db.update(t).set({ [k]: true })"), false)
	if message := unfilteredWriteMessage(boolean, nil); !strings.Contains(message, "is distinct from") {
		t.Errorf("boolean without a column name: got %q", message)
	}
}
