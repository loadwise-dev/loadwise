package migrations

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestPostgresDoMigrations(t *testing.T) {
	const foreignKey = "ALTER TABLE orders ADD CONSTRAINT fk FOREIGN KEY (user_id) REFERENCES users(id);"
	for _, sample := range []struct {
		query        string
		ids          []string
		line, column float64
	}{
		{"DO $$ BEGIN\n  " + foreignKey + "\nEXCEPTION WHEN duplicate_object THEN null;\nEND $$;",
			[]string{"migration-constraint-not-valid", "migration-missing-lock-timeout"}, 2, 26},
		{"DO LANGUAGE plpgsql $block$ BEGIN\n  CREATE INDEX i ON orders(total);\nEND; $block$;",
			[]string{"migration-index-not-concurrent", "migration-missing-lock-timeout"}, 2, 3},
		{"DO $$ BEGIN SELECT '😀;'; CREATE INDEX i ON orders(total); END $$;",
			[]string{"migration-index-not-concurrent", "migration-missing-lock-timeout"}, 1, 27},
		{"DO $$ BEGIN CREATE INDEX CONCURRENTLY i ON orders(total); END $$;",
			[]string{"migration-concurrent-in-transaction"}, 1, 13},
		{"DO $$ BEGIN IF true THEN " + foreignKey + " END IF; END $$;", []string{"migration-unparsed"}, 1, 1},
		{"DO $$ BEGIN LOOP DROP TABLE orders; END LOOP; END $$;", []string{"migration-unparsed"}, 1, 1},
		{"DO $$ BEGIN EXECUTE 'DROP TABLE orders'; END $$;", []string{"migration-unparsed"}, 1, 1},
		{"DO $$ BEGIN SELECT 'ALTER TABLE orders DROP COLUMN price;'; END $$;", nil, 0, 0},
	} {
		extracted, err := extractSQLText(sample.query, "postgres", "block.sql")
		if err != nil {
			t.Fatal(err)
		}
		if extracted.statementCount != 1 {
			t.Errorf("%q counted as %d statements", sample.query, extracted.statementCount)
		}
		annotateUnit(extracted.operations, false, "postgres")
		migration := &unit{framework: "sql", dialect: "postgres", operations: extracted.operations}
		findings := checkPostgresUnit(migration, newPostgresRegistry())
		if ids := ruleIDs(findings); !slices.Equal(ids, sample.ids) {
			t.Errorf("%q: got %v, want %v", sample.query, ids, sample.ids)
		}
		for _, finding := range findings {
			line, column := findingNumber(finding, "line"), findingNumber(finding, "column")
			if line != sample.line || column != sample.column {
				t.Errorf("%q: got %v:%v, want %v:%v", sample.query, line, column, sample.line, sample.column)
			}
		}
	}
}

func TestDoTransactionIndependentOfMigrationWrapper(t *testing.T) {
	const index = "CREATE INDEX CONCURRENTLY i ON orders(total);"
	const block = "DO $$ BEGIN " + index + " END $$;"
	const typeorm = "export class M { transaction = false; async up(queryRunner: QueryRunner) { await queryRunner.query('%s'); } }"
	for _, sample := range []struct {
		name, path, content, advice string
	}{
		{"raw query outside DO", "migrations/001.ts", fmt.Sprintf(typeorm, index), ""},
		{"raw query inside DO", "migrations/001.ts", fmt.Sprintf(typeorm, block), "DO block"},
		{"standalone", "migrations/001.sql", block, "DO block"},
		{"Drizzle", "drizzle/001/migration.sql", block, "outside the Drizzle migrator"},
		{"Prisma 8", "migrations/app/001/ops.json", `[{"target":{"id":"postgres"},"execute":[{"sql":"` + block + `"}]}]`, "outside Prisma 8"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			files := map[string]string{
				"/p/package.json":   `{"dependencies":{"pg":"8"}}`,
				"/p/" + sample.path: sample.content,
			}
			if strings.HasPrefix(sample.path, "drizzle/") {
				files["/p/drizzle.config.ts"] = "export default {dialect:'postgresql'}"
			}
			findings, err := checkProjectMigrations(vfstest.FromMap(files, false), "/p")
			if err != nil {
				t.Fatal(err)
			}
			if sample.advice == "" {
				if len(findings) > 0 {
					t.Fatalf("unexpected warnings: %v", ruleIDs(findings))
				}
				return
			}
			if len(findings) != 1 || findings[0].RuleID() != "migration-concurrent-in-transaction" {
				t.Fatalf("expected transaction warning, got %v", ruleIDs(findings))
			}
			value, _ := findings[0].Get("suggestion")
			suggestion, _ := value.(string)
			if !strings.Contains(suggestion, "DO block") || !strings.Contains(suggestion, sample.advice) || strings.Contains(suggestion, "callback") {
				t.Fatalf("wrong advice: %s", suggestion)
			}
		})
	}
}
