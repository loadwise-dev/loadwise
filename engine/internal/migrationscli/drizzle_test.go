package migrationscli

import (
	"strings"
	"testing"
)

func TestDrizzleMigrationDirectories(t *testing.T) {
	for _, out := range []string{"drizzle", "migrations"} {
		t.Run(out, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, root, "drizzle.config.ts", "export default {dialect:'postgresql',out:'./"+out+"'}")
			writeFile(t, root, out+"/0000_init.sql", "CREATE TABLE users (email text);")
			file := out + "/20261024000000_index/migration.sql"
			writeFile(t, root, file, "CREATE INDEX CONCURRENTLY users_email ON users(email);")
			res := Run(Options{Cwd: root, Args: []string{"--json"}})
			if res.Code != 1 || !strings.Contains(res.Stderr, "All 2 migration") || !strings.Contains(res.Stdout, file) || !strings.Contains(res.Stdout, "migration-concurrent-in-transaction") {
				t.Fatalf("expected both layouts in Drizzle transactions: %+v", res)
			}
		})
	}
}

func TestEmptyDrizzleMigrationDirectoryNote(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "drizzle.config.ts", "export default {dialect:'postgresql'}")
	res := Run(Options{Cwd: root})
	if res.Code != 0 || !strings.Contains(res.Stderr, "No migration files") || !strings.Contains(res.Stderr, "drizzle") {
		t.Fatalf("%+v", res)
	}
}

func TestExplicitDrizzleMigrationsKeepConfigAndScope(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "drizzle.config.ts", "export default {dialect:'postgresql',out:'./db/changes'}")
	const folder = "db/changes/001_index"
	const nested = folder + "/migration.sql"
	const flat = "db/changes/002_index.sql"
	const query = "CREATE INDEX CONCURRENTLY idx ON users(email);"
	writeFile(t, root, nested, query)
	writeFile(t, root, flat, query)
	writeFile(t, root, "other/001_index/migration.sql", query)
	for _, selected := range []string{nested, folder, flat} {
		t.Run(selected, func(t *testing.T) {
			result := Run(Options{Cwd: root, Args: []string{selected, "--json"}})
			if result.Code != 1 || !strings.Contains(result.Stderr, "All 1 migration") || !strings.Contains(result.Stdout, "migration-concurrent-in-transaction") || !strings.Contains(result.Stdout, "outside the Drizzle migrator") {
				t.Fatalf("expected exactly one Drizzle migration: %+v", result)
			}
		})
	}
	result := Run(Options{Cwd: root, Args: []string{nested, "other/001_index/migration.sql", "--dialect", "postgres", "--json"}})
	if result.Code != 1 || !strings.Contains(result.Stderr, "All 2 migration") || !strings.Contains(result.Stdout, nested) || strings.Contains(result.Stdout, "other/") {
		t.Fatalf("unrelated SQL must keep plain transaction semantics: %+v", result)
	}
}

func TestEmptyDrizzleGroupDoesNotHideOtherMigrations(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "drizzle.config.ts", "export default {dialect:'postgresql',out:'./migrations'}")
	file := "migrations/legacy/001.sql"
	writeFile(t, root, file, "CREATE INDEX idx ON users(email);")
	res := Run(Options{Cwd: root, Args: []string{"--json"}})
	if res.Code != 1 || !strings.Contains(res.Stdout, file) || strings.Contains(res.Stderr, "No migration files") {
		t.Fatalf("%+v", res)
	}
}
