package schema

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestRepeatedCreateTableDeclaresOneIndex(t *testing.T) {
	const table = "CREATE TABLE IF NOT EXISTS keys (id int PRIMARY KEY, hash text UNIQUE);"
	for _, sample := range []struct {
		label, script string
		want          int
	}{
		{"two dialect branches", "if (postgres) { await sql`" + table + "` } else { await sql`" + table + "` }", 2},
		{"a branch that adds a constraint", "await sql`CREATE TABLE keys (hash text UNIQUE)`; await sql`CREATE TABLE keys (hash text UNIQUE, name text UNIQUE)`", 2},
		{"one statement declaring it twice", "await sql`CREATE TABLE keys (hash text UNIQUE, UNIQUE (hash))`", 2},
		{"second branch declaring it twice", "if (pg) { await sql`CREATE TABLE keys (hash text UNIQUE)` } else { await sql`CREATE TABLE keys (hash text UNIQUE, UNIQUE (hash))` }", 2},
		{"recreated after a drop", "await sql`" + table + "`; await sql`DROP TABLE keys`; await sql`" + table + "`", 2},
		{"tables in two schemas", "await sql`CREATE TABLE a.keys (hash text UNIQUE)`; await sql`CREATE TABLE b.keys (hash text UNIQUE)`", 2},
		{"mixed-case search path setting", "await sql`SET Search_Path TO a; CREATE TABLE keys (hash text UNIQUE)`; await sql`SET Search_Path TO b; CREATE TABLE keys (hash text UNIQUE)`", 2},
	} {
		files := vfstest.FromMap(map[string]string{"/work/migrations/001.ts": sample.script}, true)
		if live := scanMigrations(files, "/work").Live; len(live) != sample.want {
			t.Errorf("%s: got %d indexes %+v", sample.label, len(live), live)
		}
	}
}
