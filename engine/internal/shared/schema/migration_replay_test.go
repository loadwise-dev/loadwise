package schema

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestPostgresGeneratedConstraintNames(t *testing.T) {
	const column = "tail_abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuv"
	const pair = "ALTER TABLE entries ADD UNIQUE (tenant," + column + ");"
	const shortName = "entries_tenant_tail_abcdefghijklmnopqrstuvwxyzabcdefghijklm_key"
	const drop = `ALTER TABLE "Events" DROP CONSTRAINT "Events_pkey";`
	const primary = `ALTER TABLE ONLY public."Events" ADD CONSTRAINT "Events_pkey" PRIMARY KEY (slug);`
	for _, sample := range []struct {
		label, create, remove string
		want                  int
	}{
		{"unnamed primary", "CREATE TABLE entries (slug text PRIMARY KEY);", "ALTER TABLE entries DROP CONSTRAINT IF EXISTS entries_pkey;", 0},
		{"explicit primary", "CREATE TABLE entries (slug text, CONSTRAINT custom PRIMARY KEY (slug));", "ALTER TABLE entries DROP CONSTRAINT entries_pkey;", 1},
		{"clipped columns", pair, "ALTER TABLE entries DROP CONSTRAINT " + shortName + ";", 0},
		{"different suffix", pair, "ALTER TABLE entries DROP CONSTRAINT " + strings.TrimSuffix(shortName, "_key") + "_pk;", 1},
		{"dump primary", primary, drop, 0},
		{"ordinary index after dump", primary + `CREATE INDEX by_org ON "Events"(organization_id);`, drop, 1},
		{"index in another schema", primary + `CREATE INDEX by_org ON audit."Events"(organization_id);`, drop, 2},
		{"unqualified conflicting primary", primary + `ALTER TABLE "Events" ADD CONSTRAINT alt PRIMARY KEY (id);`, drop, 2},
		{"other constraint", strings.Replace(primary, "PRIMARY KEY", "UNIQUE", 1), drop, 1},
		{"nondefault schema", strings.Replace(primary, "public.", "audit.", 1), drop, 1},
		{"ambiguous schema", primary + strings.Replace(primary, "public.", "audit.", 1), drop, 2},
	} {
		files := vfstest.FromMap(map[string]string{
			"/work/package.json":       postgresManifest,
			"/work/migrations/001.sql": sample.create,
			"/work/migrations/002.sql": sample.remove,
		}, true)
		if live := scanMigrations(files, "/work").Live; len(live) != sample.want {
			t.Errorf("%s got %+v", sample.label, live)
		}
	}
}

func TestPreMigrationSchemaReplaysBeforeDatedScripts(t *testing.T) {
	for _, sample := range []struct {
		filename string
		want     int
	}{
		{"pre-migrations-schema.sql", 0},
		{"pre_migration_schema.sql", 0},
		{"post-migrations-schema.sql", 1},
		{"other-pre-migrations-schema.sql", 1},
	} {
		files := vfstest.FromMap(map[string]string{
			"/work/migrations/" + sample.filename:      "CREATE TABLE reports (id int PRIMARY KEY);",
			"/work/migrations/1712000123456-Remove.ts": "await runner.query('DROP TABLE reports;')",
		}, true)
		if live := scanMigrations(files, "/work").Live; len(live) != sample.want {
			t.Errorf("%s got %+v", sample.filename, live)
		}
	}
}

func TestUnnamedForeignKeysDoNotCreateIndexes(t *testing.T) {
	files := vfstest.FromMap(map[string]string{
		"/work/migrations/001.sql": `CREATE TABLE events (
			id int PRIMARY KEY, owner_id int, team_id int,
			CONSTRAINT FOREIGN KEY (owner_id) REFERENCES owners(id),
			CONSTRAINT named FOREIGN KEY (team_id) REFERENCES teams(id),
			CONSTRAINT foreign_ref UNIQUE (owner_id,team_id)
		);
		ALTER TABLE events ADD CONSTRAINT FOREIGN KEY (team_id) REFERENCES teams(id);`,
	}, true)
	if live := scanMigrations(files, "/work").Live; len(live) != 2 || !live[0].Primary || live[1].Name != "foreign_ref" || !live[1].Unique {
		t.Fatalf("got %+v", live)
	}
}

func TestDropPrimaryKeyKeepsOtherIndexes(t *testing.T) {
	files := vfstest.FromMap(map[string]string{
		"/work/migrations/001.sql": `CREATE TABLE teams(id int PRIMARY KEY);
			CREATE TABLE events (slug text PRIMARY KEY, code int UNIQUE);
			ALTER TABLE events DROP PRIMARY KEY, ADD COLUMN id int PRIMARY KEY FIRST;
			CREATE UNIQUE INDEX new_slug ON events(slug);`,
	}, true)
	live := scanMigrations(files, "/work").Live
	if len(live) != 4 || live[0].Table != "teams" || live[1].Keys[0].Column != "code" || !live[2].Primary || live[2].Keys[0].Column != "id" || live[3].Name != "new_slug" {
		t.Fatalf("got %+v", live)
	}
}
