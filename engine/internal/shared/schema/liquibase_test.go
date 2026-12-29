package schema

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestLiquibaseForwardDrops(t *testing.T) {
	const seed = `
CREATE TABLE public.ids (id INT PRIMARY KEY);
CREATE INDEX ids_lookup ON public.ids(id);
CREATE INDEX events_lookup ON public.events(user_id, created_at);
ALTER TABLE ONLY public.items ADD CONSTRAINT unique_items UNIQUE (item_id, name);
CREATE INDEX item_lookup ON public.items(item_id);
`
	const changelog = `databaseChangeLog:
  - changeSet:
      changes:
        - dropIndex: {tableName: items, indexName: item_lookup}
  - changeSet:
      changes:
        - sqlFile:
            dbms: postgresql
            path: seed/schema_postgres.sql
            relativeToChangelogFile: true
  - changeSet:
      changes:
        - dropIndex:
            tableName: events
            indexName: events_lookup
        - dropUniqueConstraint: {tableName: items, constraintName: unique_items}
        - dropTable: {tableName: ids}
      rollback:
        - dropIndex: {tableName: items, indexName: item_lookup}
  - changeSet:
      dbms: postgresql
      changes:
        - addUniqueConstraint:
            tableName: items
            columnNames: item_id
            constraintName: new_items
        - createIndex:
            tableName: events
            indexName: events_lookup
            columns:
              - column: {name: account_id}
              - column: {name: created_at}
`
	files := map[string]string{
		"/project/migrations/seed/schema_postgres.sql": seed,
		"/project/migrations/seed/schema_mysql.sql":    seed,
		"/project/migrations/catalog.yaml":             changelog,
	}
	live := scanMigrations(vfstest.FromMap(files, false), "/project").Live
	var postgres, mysql int
	for _, index := range live {
		if MigrationDialect(*index.Directory) == "mysql" {
			mysql++
			continue
		}
		postgres++
		switch index.Name {
		case "item_lookup":
		case "events_lookup":
			if index.Constraint || index.Unique || len(index.Keys) != 2 || index.Keys[0].Column != "account_id" {
				t.Errorf("incorrect replacement index: %+v", index)
			}
		case "new_items":
			if !index.Constraint || !index.Unique || len(index.Keys) != 1 || index.Keys[0].Column != "item_id" || index.File != "/project/migrations/catalog.yaml" || index.At == 0 {
				t.Errorf("incorrect replacement constraint: %+v", index)
			}
		default:
			t.Errorf("obsolete index survived: %+v", index)
		}
	}
	if postgres != 3 || mysql != 5 {
		t.Errorf("expected lookup and two replacements in postgres, untouched mysql, got %+v", live)
	}
}

func TestLiquibaseMixedCaseDropsAndReplacements(t *testing.T) {
	const seed = `
CREATE TABLE public.Users (id INT PRIMARY KEY, email TEXT);
CREATE INDEX IDX_USERS_EMAIL ON public.Users(email);
ALTER TABLE ONLY public.Users ADD CONSTRAINT UQ_USERS_EMAIL UNIQUE (email);
`
	const changelog = `databaseChangeLog:
  - changeSet:
      changes:
        - sqlFile:
            dbms: postgresql
            path: seed/schema_postgres.sql
            relativeToChangelogFile: true
  - changeSet:
      dbms: postgresql
      changes:
        - dropIndex:
            tableName: Users
            indexName: IDX_USERS_EMAIL
        - dropUniqueConstraint:
            tableName: Users
            constraintName: UQ_USERS_EMAIL
        - addUniqueConstraint:
            tableName: Users
            columnNames: id,email
            constraintName: UQ_USERS_ID_EMAIL
`
	files := map[string]string{
		"/project/migrations/seed/schema_postgres.sql": seed,
		"/project/migrations/seed/schema_mysql.sql":    seed,
		"/project/migrations/catalog.yaml":             changelog,
	}
	live := scanMigrations(vfstest.FromMap(files, false), "/project").Live
	var postgres, mysql int
	for _, index := range live {
		if MigrationDialect(*index.Directory) == "mysql" {
			mysql++
			continue
		}
		postgres++
		if index.Primary {
			continue
		}
		if index.Name != "uq_users_id_email" || index.Spelling != "UQ_USERS_ID_EMAIL" || !index.Constraint || !index.Unique || len(index.Keys) != 2 {
			t.Fatalf("unexpected surviving postgres index: %+v", index)
		}
	}
	if postgres != 2 || mysql != 3 {
		t.Fatalf("expected primary key and replacement constraint in postgres and untouched mysql, got %+v", live)
	}
}

func TestLiquibaseLeavesUnprovenDropsAlone(t *testing.T) {
	const seed = "CREATE INDEX old_index ON public.events(user_id);"
	const valid = `databaseChangeLog:
  - changeSet:
      changes:
        - sqlFile: {dbms: postgresql, path: seed/catalog_postgres.sql, relativeToChangelogFile: true}
  - changeSet:
      dbms: postgresql
      changes:
        - dropIndex: {tableName: events, indexName: old_index}
`
	for _, change := range []struct{ before, after string }{
		{"seed/", "other/"},
		{"relativeToChangelogFile: true", "relativeToChangelogFile: false"},
		{"dbms: postgresql, path", "dbms: mysql, path"},
		{"dbms: postgresql\n", "dbms: mysql\n"},
		{"dbms: postgresql\n", "context: sandbox\n"},
		{"dbms: postgresql\n", "preConditions: []\n"},
		{"changes:\n        - dropIndex", "rollback:\n        - dropIndex"},
		{"tableName: events", "tableName: another"},
		{"tableName: events", "schemaName: other, tableName: events"},
		{"indexName: old_index", "indexName: other_index"},
		{"dropIndex: {tableName: events, indexName:", "dropUniqueConstraint: {tableName: events, constraintName:"},
		{"databaseChangeLog:", "unrelated:"},
		{"databaseChangeLog:", "databaseChangeLog: ["},
	} {
		files := map[string]string{
			"/project/migrations/seed/catalog_postgres.sql": seed,
			"/project/migrations/seed/catalog_mysql.sql":    seed,
			"/project/migrations/changes.yml":               strings.Replace(valid, change.before, change.after, 1),
		}
		if live := scanMigrations(vfstest.FromMap(files, false), "/project").Live; len(live) != 2 {
			t.Errorf("unexpected suppression after %q: %+v", change.after, live)
		}
	}
}
