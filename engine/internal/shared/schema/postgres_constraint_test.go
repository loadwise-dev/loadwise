package schema

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

const postgresManifest = `{"dependencies":{"pg":"8"}}`

func TestPostgresUniqueConstraintDrops(t *testing.T) {
	const pair = "ALTER TABLE entries ADD UNIQUE (tenant, code);"
	const drop = "ALTER TABLE entries DROP CONSTRAINT entries_tenant_code_key;"
	const inline = "CREATE TABLE entries (code char(9) UNIQUE);"
	const repair = "DO $$ BEGIN IF EXISTS (SELECT 1 FROM pg_catalog.pg_class i LEFT JOIN pg_catalog.pg_constraint c ON c.conindid = i.oid WHERE i.relname = 'entries_code_key' AND c.contype IS DISTINCT FROM 'u') THEN DROP INDEX IF EXISTS entries_code_key; ALTER TABLE entries ADD UNIQUE(code); END IF; END; $$;"
	for _, sample := range []struct {
		name, create, change, manifest string
		count                          int
	}{
		{"implicit pair", pair, drop, postgresManifest, 0},
		{"inline", inline, "ALTER TABLE entries DROP CONSTRAINT IF EXISTS entries_code_key;", postgresManifest, 0},
		{"wrong table", pair, "ALTER TABLE other DROP CONSTRAINT entries_tenant_code_key;", postgresManifest, 1},
		{"same suffix", pair, "ALTER TABLE entries DROP CONSTRAINT entries_code_tenant_key;", postgresManifest, 1},
		{"explicit name", "ALTER TABLE entries ADD CONSTRAINT named_key UNIQUE (tenant, code);", drop, postgresManifest, 1},
		{"drop index", pair, "DROP INDEX entries_tenant_code_key;", postgresManifest, 1},
		{"ordinary index", "CREATE UNIQUE INDEX entries_tenant_code_key ON entries (tenant,code);", drop, postgresManifest, 1},
		{"ambiguous", pair, drop, `{"dependencies":{"pg":"8","mysql2":"1"}}`, 1},
		{"other dialect", pair, drop, `{"dependencies":{"mysql2":"1"}}`, 1},
		{"unknown", pair, drop, "{}", 1},
		{"same keys twice", pair + pair, drop, postgresManifest, 1},
		{"index repair on a fresh database", inline, repair + "ALTER TABLE entries DROP CONSTRAINT entries_code_key;", postgresManifest, 0},
		{"index repair on an older database", "CREATE UNIQUE INDEX entries_code_key ON entries(code);", repair, postgresManifest, 1},
		{"rename constraint", pair, "ALTER TABLE entries RENAME CONSTRAINT entries_tenant_code_key TO changed; ALTER TABLE entries DROP CONSTRAINT changed;", postgresManifest, 0},
		{"other schema", "ALTER TABLE first.entries ADD UNIQUE (tenant, code);", "ALTER TABLE second.entries DROP CONSTRAINT entries_tenant_code_key;", postgresManifest, 1},
		{"case folded", pair, "ALTER TABLE ENTRIES DROP CONSTRAINT entries_tenant_code_key;", postgresManifest, 0},
		{"quoted table", pair, `ALTER TABLE "entries" DROP CONSTRAINT entries_tenant_code_key;`, postgresManifest, 0},
		{"distinct tables", "ALTER TABLE west.entries ADD UNIQUE(tenant,code); ALTER TABLE east.entries ADD UNIQUE(tenant,code);", "ALTER TABLE east.entries DROP CONSTRAINT entries_tenant_code_key;", postgresManifest, 1},
		{"long name", "ALTER TABLE entries ADD UNIQUE (tenant, a_very_long_column_with_far_too_many_characters_to_fit);", "ALTER TABLE entries DROP CONSTRAINT entries_tenant_a_very_long_column_with_far_too_many_characters_to_fit_key;", postgresManifest, 1},
		{"different case", pair, `ALTER TABLE entries DROP CONSTRAINT "Entries_tenant_code_key";`, postgresManifest, 1},
		{"original key", pair, "ALTER TABLE entries RENAME COLUMN code TO sku;" + drop, postgresManifest, 0},
	} {
		files := vfstest.FromMap(map[string]string{
			"/work/package.json":               postgresManifest,
			"/work/app/package.json":           sample.manifest,
			"/work/app/src/migrations/001.sql": sample.create,
			"/work/app/src/migrations/002.sql": sample.change,
		}, true)
		if got := scanMigrations(files, "/work").Live; len(got) != sample.count {
			t.Errorf("%s: got %d, want %d", sample.name, len(got), sample.count)
		}
	}
}

func TestPostgresUsingIndex(t *testing.T) {
	const create = "CREATE UNIQUE INDEX CONCURRENTLY original ON entries (tenant,code);"
	const attach = "ALTER TABLE entries ADD CONSTRAINT owned UNIQUE USING INDEX original;"
	const drop = "ALTER TABLE entries DROP CONSTRAINT owned;"
	for _, sample := range []struct {
		name, sql, want string
		constraint      bool
	}{
		{"attached", create + attach, "owned", true},
		{"dropped", create + attach + drop, "", false},
		{"old index name", create + attach + "DROP INDEX original;", "owned", true},
		{"ordinary index", "CREATE INDEX original ON entries (tenant,code);" + attach + drop, "original", false},
		{"partial", "CREATE UNIQUE INDEX original ON entries (tenant,code) WHERE active;" + attach + drop, "original", false},
		{"expression", "CREATE UNIQUE INDEX original ON entries (tenant,lower(code));" + attach + drop, "original", false},
		{"other table", create + "ALTER TABLE other ADD CONSTRAINT owned UNIQUE USING INDEX original;" + drop, "original", false},
		{"other name", create + "ALTER TABLE entries ADD CONSTRAINT owned UNIQUE USING INDEX different;" + drop, "original", false},
		{"dropped in swap", create + attach + "ALTER TABLE entries DROP CONSTRAINT owned, ADD CONSTRAINT replacement UNIQUE USING INDEX other;", "", false},
		{"retained after swap", create + "ALTER TABLE entries DROP CONSTRAINT other, ADD CONSTRAINT owned UNIQUE USING INDEX original;", "owned", true},
		{"renamed before adoption", create + "ALTER INDEX original RENAME TO newer; ALTER TABLE entries ADD CONSTRAINT owned UNIQUE USING INDEX newer;" + drop, "", false},
	} {
		files := vfstest.FromMap(map[string]string{"/work/package.json": postgresManifest, "/work/migrations/001.sql": sample.sql}, true)
		got := scanMigrations(files, "/work").Live
		if sample.want == "" {
			if len(got) != 0 {
				t.Errorf("%s: retained %+v", sample.name, got)
			}
			continue
		}
		if len(got) != 1 || got[0].Spelling != sample.want || got[0].Constraint != sample.constraint {
			t.Errorf("%s: got %+v", sample.name, got)
		}
	}
}

func TestPostgresConstraintSwapKeepsReplacementOrder(t *testing.T) {
	const initial = "CREATE INDEX by_parent ON children(parent); CREATE UNIQUE INDEX CONCURRENTLY pair ON children(parent,code);"
	const attach = "ALTER TABLE children ADD CONSTRAINT pair_key UNIQUE USING INDEX pair;"
	const swap = "CREATE UNIQUE INDEX CONCURRENTLY reversed ON children(code,parent); ALTER TABLE children DROP CONSTRAINT pair_key, ADD CONSTRAINT reversed_key UNIQUE USING INDEX reversed;"
	files := vfstest.FromMap(map[string]string{
		"/work/postgresql/migrations/1.sql": initial,
		"/work/postgresql/migrations/2.sql": attach,
		"/work/postgresql/migrations/3.sql": swap,
		"/work/mysql/migrations/1.sql":      initial + attach + swap,
		"/work/package.json":                postgresManifest,
	}, true)
	live := scanMigrations(files, "/work").Live
	var names []string
	for _, index := range live {
		names = append(names, index.Spelling)
		if index.Spelling == "reversed_key" && (!index.Constraint || len(index.Keys) != 2 || index.Keys[0].Column != "code") {
			t.Errorf("wrong replacement %+v", index)
		}
	}
	if !slices.Contains(names, "pair") || !slices.Contains(names, "reversed") || !slices.Contains(names, "reversed_key") || len(names) != 5 {
		t.Errorf("unexpected live indexes %v", names)
	}
}
