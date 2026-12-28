package migrationscli

import (
	"strings"
	"testing"
)

const prismaOpsDir = "migrations/app/20261223T1742_add_idx/"

func TestPrismaOpsMigration(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "migrations/snapshots/abc/ignored.sql", "DROP TABLE users;")
	writeFile(t, root, "migrations/app/20261223T1741_init/ops.json", `[{"target":{"id":"postgres"},"execute":[{"sql":"CREATE TABLE users(email text)"},{"sql":"CREATE INDEX first_idx ON users(email)"}]}]`)
	writeFile(t, root, prismaOpsDir+"ops.json", `[{"id":"index.users.second_idx","target":{"id":"postgres"},
        "precheck":[{"sql":"DROP TABLE users"}],
        "execute":[{"sql":"CREATE INDEX second_idx ON users(email)"}],
        "postcheck":[{"sql":"DROP TABLE users"}]}]`)
	writeFile(t, root, prismaOpsDir+"migration.ts", `class M extends Migration {
      get operations() {
        return [
          this.createIndex({table:"users",index:"second_idx",columns:["email"]}),
        ];
      }
    }`)
	res := Run(Options{Cwd: root, Args: []string{"--json"}})
	if res.Code != 1 || !strings.Contains(res.Stderr, "All 2 migration") || !strings.Contains(res.Stdout, prismaOpsDir+"migration.ts") ||
		!strings.Contains(res.Stdout, "migration-index-not-concurrent") || !strings.Contains(res.Stdout, "outside Prisma") ||
		strings.Contains(res.Stdout, "first_idx") || strings.Contains(res.Stdout, "migration-breaking-drop") {
		t.Fatalf("%+v", res)
	}
}

func TestPrismaOpsSingleStatementInTransaction(t *testing.T) {
	root := t.TempDir()
	file := prismaOpsDir + "ops.json"
	writeFile(t, root, file, `[{"target":{"id":"postgres"},
      "execute":[{"sql":"CREATE INDEX CONCURRENTLY idx ON users(email)"}]}]`)
	res := Run(Options{Cwd: root, Args: []string{"--json"}})
	if res.Code != 1 || !strings.Contains(res.Stdout, file) || !strings.Contains(res.Stdout, "migration-concurrent-in-transaction") || !strings.Contains(res.Stdout, "outside Prisma") {
		t.Fatalf("%+v", res)
	}
}

func TestPrismaOpsAmbiguousSourceUsesPlanPosition(t *testing.T) {
	root := t.TempDir()
	file := prismaOpsDir + "ops.json"
	writeFile(t, root, file, `[{"id":"index.users.idx","target":{"id":"postgres"},"execute":[
       {"sql":"CREATE INDEX idx ON users(email)"}
    ]}]`)
	writeFile(t, root, prismaOpsDir+"migration.ts", `class M extends Migration {
        get operations() { return [
            this.createIndex({table:"users",index:"idx"}),
            this.createIndex({table:"users",index:"idx"}),
        ] }
    }`)
	res := Run(Options{Cwd: root, Args: []string{"--json"}})
	if res.Code != 1 || !strings.Contains(res.Stdout, file) || !strings.Contains(res.Stdout, `"line": 2`) {
		t.Fatalf("%+v", res)
	}
}

func TestPrismaOpsInvalidPlan(t *testing.T) {
	for _, plan := range []string{"[", "{}", `[{}]`, `[{"execute":[{"sql":42}]}]`} {
		root := t.TempDir()
		file := prismaOpsDir + "ops.json"
		writeFile(t, root, file, plan)
		res := Run(Options{Cwd: root, Args: []string{"--json"}})
		if res.Code != 2 || !strings.Contains(res.Stderr, file) {
			t.Fatalf("plan %q: %+v", plan, res)
		}
	}
}

func TestPrismaOpsBaselineUsesExecutedSQL(t *testing.T) {
	root := t.TempDir()
	file := prismaOpsDir + "ops.json"
	writeFile(t, root, file, `[{"target":{"id":"sqlite"},"execute":[{"sql":"DROP TABLE customers"}]}]`)
	if res := Run(Options{Cwd: root, Args: []string{"--write-baseline"}}); res.Code != 0 || !strings.Contains(res.Stdout, "Wrote 1 migration") {
		t.Fatalf("%+v", res)
	}
	if res := Run(Options{Cwd: root, Args: []string{"--json", file}}); res.Code != 0 || strings.Contains(res.Stdout, "migration-breaking-drop") {
		t.Fatalf("%+v", res)
	}
	writeFile(t, root, file, `[{"target":{"id":"sqlite"},"execute":[{"sql":"DROP TABLE orders"}]}]`)
	if res := Run(Options{Cwd: root, Args: []string{"--json", "migrations"}}); res.Code != 1 || !strings.Contains(res.Stdout, "migration-breaking-drop") || !strings.Contains(res.Stdout, "orders") {
		t.Fatalf("%+v", res)
	}
}

func TestEmptyMigrationDirectoryNote(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "migrations/README.md", "No migrations yet.")
	res := Run(Options{Cwd: root})
	if res.Code != 0 || !strings.Contains(res.Stderr, "No migration files") {
		t.Fatalf("%+v", res)
	}
}
