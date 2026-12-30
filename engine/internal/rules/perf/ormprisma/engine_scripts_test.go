package ormprisma

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestScriptsOfSeveralEngines(t *testing.T) {
	const table = "CREATE TABLE items (id INT PRIMARY KEY, code INT, kind INT);"
	const plain = "CREATE TABLE items (id INT, code INT, kind INT);"
	const short = "CREATE INDEX head ON items (code);"
	const long = "CREATE INDEX both ON items (code, kind);"
	for _, example := range []struct {
		name          string
		files         map[string]string
		shown, hidden int
	}{
		{"whole names", map[string]string{"migration/mysql.sql": short, "migration/oracle.sql": long, "migration/hsqldb.sql": long}, 0, 0},
		{"whole name keeps its own duplicate", map[string]string{"migration/mysql.sql": short + long, "migration/oracle.sql": long}, 1, 0},
		{"leading words", map[string]string{"migrations/db2_schema.sql": table + short, "migrations/derby_schema.sql": table + long}, 0, 0},
		{"leading words keep their own duplicate", map[string]string{"migrations/db2_schema.sql": table + short + long, "migrations/derby_schema.sql": table}, 1, 0},
		{"names that prove nothing", map[string]string{
			"migrations/001_items.sql": table, "migrations/import_mysql.sql": short, "migrations/import_oracle.sql": long,
		}, 0, 1},
		{"later step after such a name", map[string]string{
			"migrations/001_items.sql": table + short, "migrations/import_mysql.sql": long, "migrations/import_oracle.sql": "",
		}, 0, 1},
		{"full schemas beside a common script", map[string]string{
			"migrations/001_items.sql": "", "migrations/import_mysql.sql": table + short, "migrations/import_oracle.sql": table + long,
		}, 0, 0},
		{"duplicate inside one such script", map[string]string{
			"migrations/001_items.sql": table, "migrations/import_mysql.sql": short + long, "migrations/import_oracle.sql": "CREATE UNIQUE INDEX other ON items (code, kind);",
		}, 1, 1},
		{"root with its own full schema", map[string]string{
			"migrations/001.sql": table + short, "migrations/mysql/001.sql": table + long, "migrations/sqlite/001.sql": table + long,
		}, 0, 0},
		{"duplicate in such a root", map[string]string{
			"migrations/001.sql": table + short + long, "migrations/mysql/001.sql": table, "migrations/sqlite/001.sql": table,
		}, 1, 0},
		{"full schemas with keys added later", map[string]string{
			"migrations/001.sql": plain + short + long, "migrations/mysql/001.sql": plain + short + long, "migrations/sqlite/001.sql": plain + short + long,
		}, 3, 0},
		{"full schemas with undo scripts", map[string]string{
			"migrations/001.up.sql": plain + short + long, "migrations/001.down.sql": "",
			"migrations/mysql/001.up.sql": plain, "migrations/mysql/001.down.sql": "DROP TABLE items;", "migrations/sqlite/001.up.sql": plain,
		}, 1, 0},
		{"table rebuilt for one engine", map[string]string{
			"migrations/V1.sql":        plain + "CREATE TABLE settings (id INT PRIMARY KEY);" + short,
			"migrations/V2.mysql.sql":  "DROP TABLE settings; CREATE TABLE settings (id INT PRIMARY KEY, name INT);" + long,
			"migrations/V2.oracle.sql": long,
		}, 1, 0},
		{"table renamed before it is rebuilt", map[string]string{
			"migrations/V1.sql":        plain + "CREATE TABLE settings (id INT PRIMARY KEY);" + short,
			"migrations/V2.mysql.sql":  "ALTER TABLE settings RENAME TO former; CREATE TABLE settings (id INT PRIMARY KEY, name INT);" + long,
			"migrations/V2.oracle.sql": long,
		}, 1, 0},
		{"table that may exist", map[string]string{
			"migrations/001_items.sql": plain, "migrations/import_mysql.sql": "CREATE TABLE IF NOT EXISTS import_log (id INT);" + short,
			"migrations/import_oracle.sql": "CREATE TABLE IF NOT EXISTS import_log (id INT);" + long,
		}, 0, 1},
		{"nested folders", map[string]string{"migrations/v1/mysql/a.sql": short, "migrations/v1/oracle/a.sql": long}, 0, 0},
		{"versions of one engine", map[string]string{
			"migrations/v1/mysql/a.sql": short, "migrations/v1/oracle/a.sql": "", "migrations/v2/mysql/a.sql": long,
		}, 1, 0},
		{"fix for one engine", map[string]string{
			"migrations/V1.mysql.sql": short, "migrations/V1.oracle.sql": "", "migrations/V2.oracle.sql": long,
		}, 0, 0},
		{"shared script", map[string]string{"migrations/V1.sql": short + long, "migrations/V2.mysql.sql": "", "migrations/V2.oracle.sql": ""}, 1, 0},
		{"shared script covered on every engine", map[string]string{
			"migrations/V1.sql": short, "migrations/V2.mysql.sql": long, "migrations/V2.oracle.sql": long,
		}, 1, 0},
		{"shared script covered on one engine", map[string]string{
			"migrations/V1.sql": short, "migrations/V2.mysql.sql": long, "migrations/V2.oracle.sql": "",
		}, 0, 1},
		{"one engine", map[string]string{"migrations/V1.mysql.sql": short, "migrations/V2.sql": long}, 1, 0},
		{"engines as subjects", map[string]string{"migrations/001_add_mysql.sql": short, "migrations/002_drop_oracle.sql": long}, 1, 0},
	} {
		t.Run(example.name, func(t *testing.T) {
			checkMigrationCounts(t, example.files, example.shown, example.hidden)
		})
	}
}

func TestTablesOfTwoSchemas(t *testing.T) {
	const live = "CREATE INDEX by_code ON app.items (code);"
	for _, example := range []struct {
		name, script  string
		shown, hidden int
	}{
		{"two named schemas", live + "CREATE INDEX by_code ON old.items (code);", 0, 1},
		{"same schema", live + "CREATE INDEX again ON app.items (code);", 1, 0},
		{"one unnamed schema", live + "CREATE INDEX again ON items (code);", 0, 1},
		{"moved to another schema", "CREATE INDEX by_code ON old.items (code); ALTER TABLE old.items SET SCHEMA app; CREATE INDEX again ON app.items (code);", 0, 1},
		{"sure replacement first", "CREATE INDEX by_code ON app.items (code); CREATE UNIQUE INDEX other ON old.items (code); CREATE INDEX again ON app.items (code);", 1, 1},
		{"search path of each part", "SET search_path TO app; CREATE INDEX by_code ON items (code); SET search_path = old, public; CREATE INDEX again ON items (code);", 0, 1},
		{"mixed-case search path setting", "SET Search_Path TO app; CREATE INDEX by_code ON items (code); SET Search_Path = old, public; CREATE INDEX again ON items (code);", 0, 1},
		{"mixed-case setting with quoted schema", "SET Search_Path TO \"app\"; CREATE INDEX by_code ON items (code); CREATE INDEX again ON \"app\".items (code);", 1, 0},
		{"constraint on the second search path", "SET search_path TO old; CREATE TABLE items (code int UNIQUE); SET search_path TO app; CREATE TABLE items (code int UNIQUE); CREATE INDEX by_code ON items (code);", 1, 0},
		{"replacement on the same search path", "SET search_path TO old; CREATE INDEX a ON items (code); SET search_path TO app; CREATE INDEX b ON items (code); CREATE INDEX c ON items (code);", 1, 1},
		{"comment before the search path", "SELECT 'é🪴'; /* app */ -- next\nSET search_path TO app; CREATE INDEX a ON items (code); -- old\n/* it's ** old */ SET search_path TO old; CREATE INDEX b ON items (code);", 0, 1},
		{"search path reset", "SET search_path TO app; RESET search_path; CREATE INDEX a ON items (code); CREATE INDEX b ON public.items (code);", 1, 0},
		{"one search path", "SET search_path TO app; CREATE INDEX by_code ON items (code); CREATE INDEX again ON app.items (code);", 1, 0},
		{"search path of a function", "CREATE INDEX by_code ON items (code); CREATE FUNCTION f() RETURNS int LANGUAGE sql SET search_path = app AS 'SELECT 1'; CREATE INDEX again ON items (code);", 1, 0},
		{"three-part names", "CREATE INDEX by_code ON \"shop\".\"dbo\".\"items\" (code); CREATE INDEX again ON \"shop\".\"dbo\".\"items\" (code);", 1, 0},
		{"database left out once", "CREATE INDEX by_code ON \"shop\".\"dbo\".\"items\" (code); CREATE INDEX again ON \"dbo\".\"items\" (code);", 1, 0},
		{"schemas of one database", "CREATE INDEX by_code ON \"shop\".\"dbo\".\"items\" (code); CREATE INDEX again ON \"shop\".\"old\".\"items\" (code);", 0, 1},
		{"two databases", "CREATE INDEX by_code ON \"shop\".\"dbo\".\"items\" (code); CREATE INDEX again ON \"store\".\"dbo\".\"items\" (code);", 0, 1},
		{"default schema", "CREATE INDEX by_code ON public.items (code); CREATE INDEX again ON items (code);", 1, 0},
	} {
		t.Run(example.name, func(t *testing.T) {
			checkMigrationCounts(t, map[string]string{"migrations/001.sql": example.script}, example.shown, example.hidden)
		})
	}
}

func TestPostgresSchemaCase(t *testing.T) {
	for _, example := range []struct {
		name, script  string
		shown, hidden int
	}{
		{"distinct quoted schemas", `CREATE INDEX a ON "Tenant".items (code); CREATE INDEX b ON "tenant".items (code);`, 0, 1},
		{"distinct search paths", `SET search_path TO "Tenant"; CREATE INDEX a ON items (code); SET search_path TO "tenant"; CREATE INDEX b ON items (code);`, 0, 1},
		{"matching quoted schema", `SET search_path TO "Tenant"; CREATE INDEX a ON items (code); CREATE INDEX b ON "Tenant".items (code);`, 1, 0},
		{"unquoted schema folds to lower case", `SET search_path TO Tenant; CREATE INDEX a ON items (code); CREATE INDEX b ON "tenant".items (code);`, 1, 0},
		{"same schema wins", `CREATE INDEX a ON "Tenant".items (code); CREATE INDEX b ON "tenant".items (code); CREATE INDEX c ON "tenant".items (code);`, 1, 1},
	} {
		t.Run(example.name, func(t *testing.T) {
			checkMigrationCounts(t, map[string]string{
				"package.json":       `{"dependencies":{"pg":"*"}}`,
				"migrations/001.sql": example.script,
			}, example.shown, example.hidden)
		})
	}
}

func TestRepeatedTablesInEngineBranches(t *testing.T) {
	const table = "CREATE TABLE items (code int UNIQUE);\n"
	const script = "{{if .Sqlite}}\n" + table + "{{else}}\n" + table + "CREATE INDEX by_code ON items (code);\n{{end}}\n"
	checkMigrationCounts(t, map[string]string{"migrations/001.sql": script}, 1, 0)
}

func TestConstraintsBelongToOneCreateStatement(t *testing.T) {
	const primary = "id INT PRIMARY KEY"
	const unique = "id INT UNIQUE"
	const extra = ", CONSTRAINT uq UNIQUE (id)"
	for _, example := range []struct {
		first, second string
		want          int
	}{
		{primary, primary + extra, 1},
		{unique, unique + extra, 1},
		{primary, unique, 0},
	} {
		script := "if (pg) { await sql`CREATE TABLE accounts (" + example.first + ")` } else { await sql`CREATE TABLE accounts (" + example.second + ")` }"
		files := schemaProject(map[string]string{"migrations/001.ts": script})
		context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
		findings := migrationFindings(context, "/project", "postgres", nil)
		if len(findings) != example.want {
			t.Errorf("%s: got %d findings, want %d", script, len(findings), example.want)
		}
		for _, finding := range findings {
			if suggestion := finding.String("suggestion"); suggestion != "" || !strings.Contains(finding.String("message"), "one index for both constraints") {
				t.Errorf("%s: expected review without a drop, got %q and %q", script, finding.String("message"), suggestion)
			}
		}
	}
}

func TestIndexPrefixInOneCreateStatement(t *testing.T) {
	const table = "CREATE TABLE items (code int, kind int, "
	const prefix = "KEY by_code (code)"
	const both = table + prefix + ", KEY both (code, kind))"
	for _, other := range []string{table + "UNIQUE (code))", table + prefix + ")"} {
		for _, script := range []string{
			"if (a) { await sql`" + other + "` } else { await sql`" + both + "` }",
			"if (a) { await sql`" + both + "` } else { await sql`" + other + "` }",
		} {
			files := schemaProject(map[string]string{"migrations/001.ts": script})
			context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
			findings := migrationFindings(context, "/project", "mysql", nil)
			if len(findings) != 1 {
				t.Errorf("%s: got %d findings, want 1", script, len(findings))
			} else if !strings.Contains(findings[0].String("coveringIndex"), "both") {
				t.Errorf("%s: wrong covering index %q", script, findings[0].String("coveringIndex"))
			}
		}
	}
}

func TestTableOwner(t *testing.T) {
	for table, want := range map[string][2]string{
		"items": {"", ""}, "app.items": {"", "app"}, "[shop].[dbo].[items]": {"shop", ""}, "[shop].[old].[items]": {"shop", "old"},
		"shop..items": {"shop", ""}, `"a.b".items`: {"", "a.b"},
		`"a..b".items`: {"", "a..b"}, "[a..b]..items": {"a..b", ""},
		"`a..b`.items": {"", "a..b"}, `"a""..b".items`: {"", `a""..b`},
	} {
		if database, owner := tableOwner(table, ""); database != want[0] || owner != want[1] {
			t.Errorf("%s: got %q and %q, want %q", table, database, owner, want)
		}
	}
}

func TestMainSchemaOfSQLite(t *testing.T) {
	const script = "CREATE INDEX by_code ON main.items (code); CREATE INDEX again ON items (code);"
	checkMigrationCounts(t, map[string]string{"sqlite/migrations/001.sql": script}, 1, 0)
	checkMigrationCounts(t, map[string]string{"postgres/migrations/001.sql": script}, 0, 1)
}

func TestSearchPathsAreReadOnce(t *testing.T) {
	const tables = 500
	var script strings.Builder
	script.WriteString("SET search_path TO app;\n")
	for table := range tables {
		fmt.Fprintf(&script, "-- %s\nCREATE INDEX a%d ON t%d (code); CREATE INDEX b%d ON t%d (code);\n", strings.Repeat("text ", 220), table, table, table, table)
	}
	started := time.Now()
	checkMigrationCounts(t, map[string]string{"migrations/001.sql": script.String()}, tables, 0)
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Errorf("took %s", elapsed)
	}
}

func checkMigrationCounts(t *testing.T, files map[string]string, wantShown, wantHidden int) {
	t.Helper()
	context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: schemaProject(files)}}
	shown, hidden := 0, 0
	for _, finding := range migrationFindings(context, "/project", "", nil) {
		if finding.String("contextualReason") == "" {
			shown++
		} else {
			hidden++
		}
	}
	if shown != wantShown || hidden != wantHidden {
		t.Errorf("got %d shown and %d hidden findings, want %d and %d", shown, hidden, wantShown, wantHidden)
	}
}
