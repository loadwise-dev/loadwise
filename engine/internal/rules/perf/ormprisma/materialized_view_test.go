package ormprisma

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestMigrationMaterializedViewIndexes(t *testing.T) {
	const create = `CREATE MATERIALIZED VIEW "DailyTotals" AS SELECT id, amount FROM totals;`
	const first = `CREATE UNIQUE INDEX CONCURRENTLY ON "DailyTotals" (id);`
	const replacement = `CREATE UNIQUE INDEX IF NOT EXISTS daily_id ON "DailyTotals" (id);`
	const drop = `DROP MATERIALIZED VIEW IF EXISTS "DailyTotals"`
	const recreate = drop + ";" + create
	const quoted = `SELECT 'DROP MATERIALIZED VIEW "DailyTotals"';`
	const description = `COMMENT ON MATERIALIZED VIEW "DailyTotals" IS 'Retired via DROP MATERIALIZED VIEW "DailyTotals"';`
	for _, example := range []struct {
		name, change, later string
		want                int
	}{
		{"recreate in one query", recreate + replacement, "", 0},
		{"template boundary", drop, create + replacement, 0},
		{"qualified list", `drop materialized view other, "public"."DailyTotals" cascade;` + create, replacement, 0},
		{"same new view", recreate + first, replacement, 1},
		{"same new view prefix", recreate + `CREATE INDEX daily ON "DailyTotals" (id);`, `CREATE UNIQUE INDEX daily_pair ON "DailyTotals" (id, amount);`, 1},
		{"later drop removes historical pair", replacement, drop, 0},
		{"different view", `DROP MATERIALIZED VIEW "DailyTotalsArchive";`, replacement, 1},
		{"conditional create", `CREATE MATERIALIZED VIEW IF NOT EXISTS "DailyTotals" AS SELECT id FROM totals;`, replacement, 1},
		{"refresh", `REFRESH MATERIALIZED VIEW "DailyTotals";`, replacement, 1},
		{"line comment", "-- " + drop + "\nSELECT 1;", replacement, 1},
		{"block comment", "/* " + drop + " */ SELECT 1;", replacement, 1},
		{"comment before live drop", "SELECT '--'; -- retired\n" + drop, create + replacement, 0},
		{"SQL value", replacement, quoted, 1},
		{"SQL description", replacement, description, 1},
		{"template value", quoted, replacement, 1},
		{"template description", description, replacement, 1},
		{"escaped apostrophe", `SELECT 'don''t; DROP MATERIALIZED VIEW "DailyTotals"';`, replacement, 1},
		{"drop after quoted value", quoted + recreate, replacement, 0},
		{"SQL drop after description", replacement, description + drop, 0},
		{"rollback only", "SELECT 1;", replacement, 1},
	} {
		t.Run(example.name, func(t *testing.T) {
			files := schemaProject(map[string]string{
				"migration/001.sql": create + first,
				"migration/002.js": "export async function up() { await db.query(`" + example.change + "`) }\n" +
					"export async function down() { await db.query(`" + drop + "`) }",
				"migration/003.sql": example.later,
			})
			context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
			if got := len(migrationFindings(context, "/project", "postgres", nil)); got != example.want {
				t.Errorf("got %d redundant indexes, want %d", got, example.want)
			}
		})
	}
}
