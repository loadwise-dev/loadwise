package ormprisma

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schemadrizzle"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestDrizzleMigrationNeedsJournalAndSnapshot(t *testing.T) {
	const sql = "CREATE TABLE accounts (user_id text, team text, PRIMARY KEY (user_id, team));--> statement-breakpoint\n" +
		"CREATE INDEX by_user ON accounts (user_id);"
	const journal = `{"dialect":"sqlite","entries":[{"idx":3,"tag":"0003_accounts","breakpoints":true}]}`
	const snapshot = `{"dialect":"sqlite","tables":{"accounts":{"name":"accounts","indexes":{
		"by_user":{"name":"by_user","columns":["user_id"],"isUnique":false}
	},"compositePrimaryKeys":{"pk":{"name":"pk","columns":["user_id","team"]}}}}}`
	for _, example := range []struct {
		name, migration, journal, snapshot string
		want                               bool
	}{
		{"recorded statement", sql, journal, snapshot, true},
		{"no journal", sql, "", snapshot, false},
		{"different tag", sql, strings.Replace(journal, "accounts", "other", 1), snapshot, false},
		{"ordinary sql", strings.Replace(sql, "--> statement-breakpoint", "", 1), journal, snapshot, false},
		{"different index", sql, journal, strings.Replace(snapshot, "user_id", "other", 1), false},
		{"different primary key", sql, journal, strings.Replace(snapshot, "team", "other", 1), false},
		{"manual repair", "DO $$ BEGIN ALTER TABLE accounts ADD COLUMN code text; END $$;--> statement-breakpoint\n" + sql, journal, snapshot, false},
		{"commented repair", "-- repair\nDO\n$$ BEGIN ALTER TABLE ACCOUNTS ADD COLUMN code text; END $$;--> statement-breakpoint\n" + sql, journal, snapshot, false},
		{"qualified table", strings.ReplaceAll(sql, " accounts ", " audit.accounts "), journal, snapshot, false},
		{"selected schema", "SET search_path TO audit;\n" + sql, journal, snapshot, false},
		{"quoted name", strings.ReplaceAll(sql, "user_id", `"USER_ID"`), journal, snapshot, false},
		{"later removal", sql, strings.Replace(journal, "]", `,{"idx":4,"tag":"0004_later","breakpoints":true}]`, 1), snapshot, false},
	} {
		files := schemaProject(map[string]string{
			"migrations/0003_accounts.sql":       example.migration,
			"migrations/meta/_journal.json":      example.journal,
			"migrations/meta/0003_snapshot.json": example.snapshot,
			"migrations/meta/0004_snapshot.json": `{"dialect":"sqlite","tables":{}}`,
		})
		context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
		rows := migrationFindings(context, "/project", "", nil)
		if len(rows) != 1 || rows[0].String("contextualReason") != "" {
			t.Errorf("%s: should keep the report without a matching source", example.name)
			continue
		}
		if got := rows[0].Plans != nil; got != example.want {
			t.Errorf("%s: got Drizzle evidence %v, want %v", example.name, got, example.want)
		}
	}
}

func TestDrizzleMySQLUniqueConstraintAsCover(t *testing.T) {
	const migration = "CREATE TABLE accounts (org int, email text, CONSTRAINT org_email UNIQUE(org,email));--> statement-breakpoint\n" +
		"CREATE INDEX by_org ON accounts (org);"
	const journal = `{"dialect":"mysql","entries":[{"idx":3,"tag":"0003_accounts","breakpoints":true},{"idx":4,"tag":"0004_next","breakpoints":true}]}`
	const snapshot = `{"dialect":"mysql","tables":{"accounts":{"name":"accounts","indexes":{
		"by_org":{"name":"by_org","columns":["org"],"isUnique":false},
		"org_email":{"name":"org_email","columns":["org","email"],"isUnique":true}
	}}}}`
	renamed := strings.ReplaceAll(snapshot, "org_email", "renamed")
	reordered := strings.Replace(snapshot, `"org","email"`, `"email","org"`, 1)
	nonunique := strings.Replace(snapshot, ":true", ":false", 1)
	conflict := strings.Replace(snapshot, `"indexes":`, `"uniqueConstraints":{"org_email":{}},"indexes":`, 1)
	postgres := strings.Replace(snapshot, `"accounts":`, `"public.accounts":`, 1)
	const twoConstraints = "CREATE TABLE accounts (org int, email text, CONSTRAINT org_email UNIQUE(org,email), CONSTRAINT by_org UNIQUE(org,email));--> statement-breakpoint\n"
	bothUnique := strings.Replace(snapshot, `["org"],"isUnique":false`, `["org","email"],"isUnique":true`, 1)
	for _, example := range []struct {
		name, sql, original, latest, dialect string
		want                                 bool
	}{
		{"exact named cover", migration, snapshot, snapshot, "mysql", true},
		{"unnamed constraint", strings.Replace(migration, "CONSTRAINT org_email ", "", 1), snapshot, snapshot, "mysql", false},
		{"different name", migration, renamed, snapshot, "mysql", false},
		{"later rename", migration, snapshot, renamed, "mysql", false},
		{"reordered columns", migration, snapshot, reordered, "mysql", false},
		{"lost uniqueness", migration, snapshot, nonunique, "mysql", false},
		{"later conflict", migration, snapshot, conflict, "mysql", false},
		{"constraint being removed", twoConstraints, bothUnique, bothUnique, "mysql", false},
		{"postgres constraint", migration, postgres, postgres, "postgresql", false},
		{"other dialect", migration, snapshot, snapshot, "sqlite", false},
	} {
		dialect := func(text string) string { return strings.Replace(text, "mysql", example.dialect, 1) }
		files := schemaProject(map[string]string{
			"migrations/0003_accounts.sql":       example.sql,
			"migrations/meta/_journal.json":      dialect(journal),
			"migrations/meta/0003_snapshot.json": dialect(example.original),
			"migrations/meta/0004_snapshot.json": dialect(example.latest),
		})
		context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
		rows := migrationFindings(context, "/project", "", nil)
		if len(rows) != 1 {
			t.Errorf("%s: expected one independently visible SQL finding, got %d", example.name, len(rows))
			continue
		}
		var got, want string
		if rows[0].Plans != nil {
			got = rows[0].Plans.String(schemadrizzle.IndexMigrationPlan)
		}
		if example.want {
			want = drizzlePair("mysql", "accounts", drizzleIndex{name: "by_org", columns: []string{"org"}}, drizzleIndex{name: "org_email", columns: []string{"org", "email"}, unique: true})
		}
		if got != want {
			t.Errorf("%s: got MySQL pairing evidence %q, want %q", example.name, got, want)
		}
	}
}

func TestDrizzleConstraintIdentity(t *testing.T) {
	lookup := drizzleIndex{name: "by_login", columns: []string{"login"}}
	standalone := drizzleIndex{name: "users_login_unique", columns: []string{"login"}, unique: true}
	inline := drizzleIndex{columns: []string{"login"}, unique: true, constraint: true}
	for _, dialect := range []string{"sqlite", "postgres"} {
		pair := drizzlePair(dialect, "users", lookup, standalone)
		other := drizzlePair(dialect, "users", lookup, inline)
		if pair == "" || other == "" || (pair == other) != (dialect == "sqlite") {
			t.Errorf("unexpected comparison of an inline constraint and a unique index for %s", dialect)
		}
	}
}

func TestDrizzleConstraintIsNotAStandaloneIndex(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"package.json": `{"dependencies":{"drizzle-orm":"1"}}`,
		"node_modules/drizzle-orm/pg-core/index.d.ts": "export function pgTable(...args: any[]): any; export function text(): any; export function unique(...args: any[]): any; export function index(...args: any[]): any; export function uniqueIndex(...args: any[]): any;",
		"schema.ts": `import { pgTable, text, unique, index, uniqueIndex } from 'drizzle-orm/pg-core';
export const accounts = pgTable('accounts',{code:text().primaryKey(), email:text()},t=>({
  constraint: unique('uq_code').on(t.code), lookup: index('by_code').on(t.code),
  standalone: uniqueIndex('by_email').on(t.email),
  retained: unique('uq_email').on(t.email)
}));`,
	})
	file := project.File(t, "schema.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	reports := map[string]string{}
	context.Reporter = func(context *rule.Context, report rule.Report) {
		if report.RuleID == redundantIndexRuleID {
			reports[context.NodeText(report.Node)] = report.Details.String("suggestion")
		}
	}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			CheckIndexUsage(node, context)
		}
	})
	if !strings.Contains(reports["constraint: unique('uq_code').on(t.code)"], "Review") ||
		!strings.Contains(reports["lookup: index('by_code').on(t.code)"], "DROP INDEX") {
		t.Fatalf("expected separate property locations and constraint advice, got %v", reports)
	}
	if len(reports) != 3 || !strings.Contains(reports["standalone: uniqueIndex('by_email').on(t.email)"], "DROP INDEX") {
		t.Fatalf("the unique constraint should replace the standalone index even if declared later: %v", reports)
	}
}

func TestDrizzleIndexesWithoutInstalledTypes(t *testing.T) {
	const prefix = "import { pgTable, index, unique, text } from 'drizzle-orm/pg-core';\n" +
		"export const users = pgTable('users', { email:text('email') }, t => ["
	const ordinary = "index('by_email').on(t.email), "
	const imports = "import { pgTable, index, text, primaryKey } from 'drizzle-orm/pg-core';\n"
	const schema = `export const accounts = pgTable('accounts', {
  userId: text('user_id'), team: text('team')
}, t => [
  primaryKey({ columns: [t.userId, t.team] }),
  index('by_user').on(t.userId)
]);`
	for _, example := range []struct {
		name, source string
		want         int
	}{
		{"direct import", imports + schema, 1},
		{"sqlite", strings.NewReplacer("pgTable", "sqliteTable", "pg-core", "sqlite-core").Replace(imports + schema), 1},
		{"mysql", strings.NewReplacer("pgTable", "mysqlTable", "pg-core", "mysql-core").Replace(imports + schema), 1},
		{"aliased builder", strings.Replace(imports, " index,", " index as lookup,", 1) + strings.Replace(schema, "index(", "lookup(", 1), 1},
		{"unrelated complex index", strings.Replace(imports+schema, "index('by_user')", "index('other').on(t.team.nullsFirst()), index('by_user')", 1), 1},
		{"unrelated nullable constraint", strings.Replace(imports+schema, "team: text('team')", "team: text('team'), extra: text('extra').unique('strict', {nulls:'not distinct'})", 1), 1},
		{"nulls first", prefix + ordinary + "index('other').on(t.email.nullsFirst())]);", 0},
		{"nulls last", prefix + ordinary + "index('other').on(t.email.nullsLast())]);", 0},
		{"only", prefix + ordinary + "index('other').onOnly(t.email)]);", 0},
		{"dynamic op", prefix + ordinary + "index('other').on(t.email.op(custom))]);", 0},
		{"constraint", prefix + "unique('ordinary').on(t.email), unique('strict').on(t.email).nullsNotDistinct()]);", 0},
		{"nested ordering", prefix + "index('ordinary').on(t.email.op('text_ops')), index('strict').on(t.email.nullsFirst().op('text_ops'))]);", 0},
		{"override", imports + "const shared = {id:text('id').primaryKey()};pgTable('users',{...shared,id:text('id')}, t=>[index('by_id').on(t.id)]);", 0},
		{"different package", strings.Replace(imports, "drizzle-orm", "other", 1) + schema, 0},
		{"wrong dialect", strings.Replace(imports, "pg-core", "sqlite-core", 1) + schema, 0},
		{"type only", strings.Replace(imports, "import", "import type", 1) + schema, 0},
		{"mixed builders", strings.Replace(imports, " index,", "", 1) + "import { index } from './helpers';\n" + schema, 0},
		{"shadowed table", imports + "function view(pgTable: any) { " + strings.TrimPrefix(schema, "export ") + " }", 0},
	} {
		project := testprogram.New(t, map[string]string{"schema.ts": example.source})
		file := project.File(t, "schema.ts")
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		count := 0
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.RuleID == redundantIndexRuleID {
				count++
			}
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				CheckIndexUsage(node, context)
			}
		})
		if count != example.want {
			t.Errorf("%s: got %d, want %d", example.name, count, example.want)
		}
	}
}
