package schema

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestRenameTableCallMovesItsIndexes(t *testing.T) {
	const create = "CREATE TABLE a (x int, y int);\nCREATE INDEX a_x ON a (x);"
	for _, sample := range []struct {
		name, rename, dropped string
		want                  []string
	}{
		{"new name dropped", "up = knex => knex.schema.renameTable('a', 'b')", "b", nil},
		{"old name dropped", "up = knex => knex.schema.renameTable('a', 'b')", "a", []string{"a_x"}},
		{"rollback with one parameter", "module.exports = { up: db => db.addColumn('a', 'z'), down: db => { return db.renameTable('a', 'c') } }", "c", []string{"a_x"}},
	} {
		scan := scanMigrations(vfstest.FromMap(map[string]string{
			"/app/package.json":       `{"dependencies":{"pg":"8.0.0"}}`,
			"/app/migrations/1_a.sql": create,
			"/app/migrations/2_b.js":  sample.rename,
			"/app/migrations/3_c.sql": "DROP TABLE " + sample.dropped + ";",
		}, true), "/app")
		var names []string
		for _, index := range scan.Live {
			names = append(names, index.Spelling)
		}
		if !slices.Equal(names, sample.want) {
			t.Errorf("%s: live indexes %v, want %v", sample.name, names, sample.want)
		}
	}
}
