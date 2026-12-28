package ormprisma

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestMigrationExportedDialectVariants(t *testing.T) {
	const narrow = "CREATE INDEX head ON items(sku);"
	const wide = "CREATE INDEX covering ON items(sku, price);"
	const table = "CREATE TABLE items (sku text NOT NULL UNIQUE);"
	const exports = "module.exports = {sql_pg, sql_sqlite};"
	const pair = "const sql_pg = `" + narrow + "`;\nconst sql_sqlite = ['" + wide + "'];\n"
	for _, example := range []struct {
		name   string
		source string
		next   string
		want   int
	}{
		{"parallel constraints", "const sql_pg = `" + table + "`; const sql_sqlite = [`" + table + "`];" + exports, "", 0},
		{"parallel indexes", pair + exports, "", 0},
		{"ordinary variables", pair + "db.exec(sql_pg); db.exec(sql_sqlite[0]);", "", 1},
		{"also executed together", pair + "db.exec(sql_pg); db.exec(sql_sqlite[0]);" + exports, "", 1},
		{"unrelated object", pair + "const options = {sql_pg, sql_sqlite}; module.exports = options;", "", 1},
		{"one exported dialect", pair + "module.exports = {sql_pg};", "", 1},
		{"aliases of same dialect", "const sql_pg = '" + narrow + "'; const sql_postgres = '" + wide + "'; module.exports = {sql_pg, sql_postgres};", "", 1},
		{"same dialect in a later migration", pair + exports, "const sql_postgresql = '" + wide + "'; const sql_sqlite = 'SELECT 1;'; module.exports = {sql_postgresql, sql_sqlite};", 1},
		{"other dialect drops index", pair + exports, "const sql_pg = '" + wide + "'; const sql_sqlite = 'DROP INDEX head;';" + exports, 1},
		{"same dialect drops index", pair + exports, "const sql_pg = ['" + wide + "', 'DROP INDEX head;']; const sql_sqlite = 'SELECT 1;';" + exports, 0},
	} {
		t.Run(example.name, func(t *testing.T) {
			files := schemaProject(map[string]string{"migrations/001.js": example.source, "migrations/002.js": example.next})
			context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
			findings := migrationFindings(context, "/project", "postgres", nil)
			if len(findings) != example.want {
				t.Fatalf("got %d findings, want %d", len(findings), example.want)
			}
		})
	}
}

func TestMigrationVariantsShareDialectFolders(t *testing.T) {
	files := schemaProject(map[string]string{
		"migrations/001.js":           "const sql_pg = 'CREATE INDEX head ON items(sku);'; const sql_sqlite = 'SELECT 1;'; module.exports = {sql_pg, sql_sqlite};",
		"migrations/postgres/002.sql": "CREATE INDEX covering ON items(sku, price);",
		"migrations/sqlite/003.sql":   "DROP INDEX head;",
	})
	context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
	if got := len(migrationFindings(context, "/project", "mysql", nil)); got != 1 {
		t.Errorf("got %d findings, want one PostgreSQL duplicate", got)
	}
}

func TestMigrationVariantAdviceAndLocation(t *testing.T) {
	const source = "// café 🌳\n" +
		"const sql_pg = `CREATE INDEX head ON items(sku); CREATE INDEX covering ON items(sku, price);`;\n" +
		"const sql_sqlite = [\n  `CREATE INDEX head ON items(sku);`,\n  `CREATE INDEX covering ON items(sku, price);`\n];\n" +
		"module.exports = {sql_pg, sql_sqlite};"
	files := schemaProject(map[string]string{"migrations/001.js": source})
	context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
	findings := migrationFindings(context, "/project", "mysql", nil)
	want := map[int]string{2: `DROP INDEX CONCURRENTLY "head";`, 4: `DROP INDEX "head";`}
	for _, finding := range findings {
		line := finding.Line()
		if suggestion, ok := want[line]; !ok || finding.String("suggestion") != suggestion {
			t.Errorf("unexpected suggestion at line %d: %s", line, finding.String("suggestion"))
		}
		delete(want, line)
	}
	if len(want) > 0 {
		t.Errorf("missing same-dialect findings %v", want)
	}
}
