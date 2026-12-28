package ormprisma

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestMigrationRootDriverFallback(t *testing.T) {
	const ddl = "CREATE INDEX by_sku ON items (sku); CREATE INDEX by_sku_price ON items (sku, price);"
	const postgres = `{"dependencies":{"pg":"8.0.0"}}`
	const mysql = `{"devDependencies":{"mysql2":"*"}}`
	for _, example := range []struct {
		manifest, dialect, want string
	}{
		{postgres, "", `DROP INDEX CONCURRENTLY "by_sku";`},
		{mysql, "", "ALTER TABLE `items` DROP INDEX `by_sku`;"},
		{postgres, "mysql", "ALTER TABLE `items` DROP INDEX `by_sku`;"},
		{`{"dependencies":{"pg":"*","mysql2":"*"}}`, "", ""},
	} {
		files := schemaProject(map[string]string{"package.json": example.manifest, "migrations/001.sql": ddl})
		context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
		findings := migrationFindings(context, "/project", example.dialect, nil)
		if len(findings) != 1 {
			t.Fatalf("got %d findings, want one", len(findings))
		}
		suggestion := findings[0].String("suggestion")
		if example.want == "" && !strings.Contains(suggestion, "DROP ") {
			continue
		}
		if suggestion != example.want {
			t.Errorf("%s with dialect %q: got %q, want %q", example.manifest, example.dialect, suggestion, example.want)
		}
	}
}

func TestMigrationIndexAdviceUsesOwningPackage(t *testing.T) {
	const ddl = "CREATE TABLE items (sku text, price int, CONSTRAINT sku_price UNIQUE(sku, price)); CREATE INDEX by_sku ON items (sku);"
	const mysql = `{"dependencies":{"mysql2":"*"}}`
	const postgres = `{"dependencies":{"pg":"*"}}`
	const mixed = `{"dependencies":{"pg":"*","mysql2":"*"}}`
	const dropMySQL = "ALTER TABLE `items` DROP INDEX `by_sku`;"
	const dropPostgres = `DROP INDEX CONCURRENTLY "by_sku";`
	for _, example := range []struct {
		name, rootDialect, manifest, parent, want string
	}{
		{"nested MySQL", "", mysql, "", dropMySQL},
		{"local driver overrides root", "postgres", mysql, "", dropMySQL},
		{"nested PostgreSQL", "mysql", postgres, "", dropPostgres},
		{"no driver", "", "{}", "", ""},
		{"conflicting drivers", "postgres", mixed, "", ""},
		{"PostgreSQL parent", "mysql", mixed, "postgresql/", dropPostgres},
		{"MySQL parent", "postgres", mixed, "mysql/", dropMySQL},
		{"unrelated parent", "postgres", mixed, "common/", ""},
		{"peer driver", "", `{"peerDependencies":{"pg":"*"}}`, "", dropPostgres},
		{"mixed peers", "mysql", `{"peerDependencies":{"pg":"*","mysql2":"*"}}`, "", ""},
		{"conflicting peer", "", `{"dependencies":{"mysql2":"*"},"peerDependencies":{"pg":"*"}}`, "", ""},
	} {
		t.Run(example.name, func(t *testing.T) {
			files := schemaProject(map[string]string{
				"packages/store/package.json":                             example.manifest,
				"packages/store/" + example.parent + "migrations/001.sql": ddl,
			})
			context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
			findings := migrationFindings(context, "/project", example.rootDialect, nil)
			if len(findings) != 1 {
				t.Fatalf("got %d findings, want one", len(findings))
			}
			suggestion := findings[0].String("suggestion")
			if example.want == "" {
				message := findings[0].String("message")
				if strings.Contains(suggestion, "DROP ") || !strings.Contains(message, "query plans") {
					t.Errorf("expected review guidance, got %q and %q", message, suggestion)
				}
			} else if suggestion != example.want {
				t.Errorf("got %q, want %q", suggestion, example.want)
			}
		})
	}
}
