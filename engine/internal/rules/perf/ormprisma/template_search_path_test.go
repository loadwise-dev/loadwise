package ormprisma

import "testing"

func TestSearchPathThatOpensATemplateLiteral(t *testing.T) {
	const first = "SET SEARCH_PATH=app;\nCREATE INDEX by_code ON items (code);"
	for name, test := range map[string]struct {
		second        string
		shown, hidden int
	}{
		"same schema":  {"CREATE INDEX again ON app.items (code);", 1, 0},
		"other schema": {"CREATE INDEX again ON old.items (code);", 0, 1},
	} {
		t.Run(name, func(t *testing.T) {
			script := "export async function up(knex: any) {\n  await knex.raw(`--sql\n" + first + "\n" + test.second + "\n`);\n}\n"
			checkMigrationCounts(t, map[string]string{"migrations/001_items.ts": script}, test.shown, test.hidden)
		})
	}
}
