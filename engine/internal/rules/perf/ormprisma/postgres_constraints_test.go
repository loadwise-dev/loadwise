package ormprisma

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestPostgresKeepsOneIndexPerCreateStatement(t *testing.T) {
	const inline = "CREATE TABLE talks (id text PRIMARY KEY, CONSTRAINT uq UNIQUE (id));"
	for _, example := range []struct {
		name, dialect, sql string
		hidden             bool
	}{
		{"postgres", "postgres", inline, true},
		{"mysql", "mysql", inline, false},
		{"sqlite", "sqlite", inline, false},
		{"unknown engine", "", inline, false},
		{"deferrable", "postgres", "CREATE TABLE talks (id text PRIMARY KEY, CONSTRAINT uq UNIQUE (id) DEFERRABLE);", false},
		{"added later", "postgres", "CREATE TABLE talks (id text PRIMARY KEY); ALTER TABLE talks ADD CONSTRAINT uq UNIQUE (id);", false},
	} {
		files := schemaProject(map[string]string{"migrations/001.sql": example.sql})
		context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
		findings := migrationFindings(context, "/project", example.dialect, nil)
		if len(findings) != 1 {
			t.Fatalf("%s: got %d findings", example.name, len(findings))
		}
		if got := findings[0].String("contextualReason") != ""; got != example.hidden {
			t.Errorf("%s: hidden %v", example.name, got)
		}
	}
}

func TestPostgresSharedIndexNeedsItsOwnPlainStatement(t *testing.T) {
	const inline = "CREATE TABLE talks (id text PRIMARY KEY, CONSTRAINT uq UNIQUE (id));"
	const introspected = "-- Current sql file was generated after introspecting the database\n"
	for _, example := range []struct {
		name, sql string
		hidden    bool
	}{
		{"option after another", "CREATE TABLE talks (id text PRIMARY KEY, CONSTRAINT uq UNIQUE (id) WITH (fillfactor = 70) DEFERRABLE);", false},
		{"option after a quoted semicolon", "CREATE TABLE talks (id text PRIMARY KEY, mark text DEFAULT ';', CONSTRAINT uq UNIQUE (id) DEFERRABLE);", false},
		{"option of a later table", inline + " CREATE TABLE votes (slug text, UNIQUE (slug) DEFERRABLE);", true},
		{"option of a foreign key", "CREATE TABLE talks (id text PRIMARY KEY, CONSTRAINT uq UNIQUE (id), owner text REFERENCES users (id) DEFERRABLE);", true},
		{"written from a live database", introspected + inline, false},
		{"one engine's branch", "{{if .Mysql}}" + inline + "{{end}}", false},
	} {
		files := schemaProject(map[string]string{"migrations/001.sql": example.sql})
		context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
		findings := migrationFindings(context, "/project", "postgres", nil)
		if len(findings) != 1 {
			t.Fatalf("%s: got %d findings", example.name, len(findings))
		}
		if got := findings[0].String("contextualReason") != ""; got != example.hidden {
			t.Errorf("%s: hidden %v", example.name, got)
		}
	}
}
