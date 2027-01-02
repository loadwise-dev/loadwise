package migrations

import (
	"slices"
	"strings"
	"testing"
)

func TestConcurrentPartitionDetachRequiresOwnTransaction(t *testing.T) {
	const detach = "ALTER TABLE orders DETACH PARTITION older CONCURRENTLY;"
	for _, sample := range []struct {
		framework, query, advice string
	}{
		{"sql", detach, ""},
		{"sql", "BEGIN; " + detach + " COMMIT;", "COMMIT"},
		{"sql", "DO $$ BEGIN " + detach + " END $$;", "outside the DO block"},
		{"drizzle", detach, "Drizzle"},
		{"prisma8", detach, "Prisma 8"},
		{"prisma", detach, ""},
		{"prisma", "SELECT 1; " + detach, "only this statement"},
		{"drizzle", "REFRESH MATERIALIZED VIEW CONCURRENTLY monthly;", ""},
	} {
		extracted, err := extractSQLText(sample.query, "postgres", "partition.sql")
		if err != nil {
			t.Fatal(err)
		}
		wrapped := sample.framework == "prisma8" || sqlFileInTransaction(sample.framework, extracted.statementCount)
		annotateUnit(extracted.operations, wrapped, "postgres")
		migration := &unit{framework: sample.framework, dialect: "postgres", operations: extracted.operations}
		findings := checkPostgresUnit(migration, newPostgresRegistry())
		if sample.advice == "" && len(findings) == 0 {
			continue
		}
		if sample.advice == "" || len(findings) != 1 || findings[0].RuleID() != "migration-concurrent-in-transaction" {
			t.Errorf("%s %q: unexpected findings %v", sample.framework, sample.query, ruleIDs(findings))
			continue
		}
		message := findings[0].String("message")
		if !strings.Contains(message, "DETACH PARTITION") || !strings.Contains(message, sample.advice) || strings.Contains(message, "IF NOT EXISTS") {
			t.Errorf("%s: wrong advice %q", sample.framework, message)
		}
	}
}

func TestConcurrentIndexAdviceMatchesCommand(t *testing.T) {
	for _, sample := range []struct {
		query, clause string
	}{
		{"CREATE INDEX CONCURRENTLY orders_idx ON orders(total)", "IF NOT EXISTS"},
		{"DROP INDEX CONCURRENTLY orders_idx", "IF EXISTS"},
		{"REINDEX INDEX CONCURRENTLY orders_idx", ""},
	} {
		extracted, err := extractSQLText("BEGIN; "+sample.query+"; COMMIT;", "postgres", "indexes.sql")
		if err != nil {
			t.Fatal(err)
		}
		annotateUnit(extracted.operations, false, "postgres")
		migration := &unit{framework: "sql", dialect: "postgres", operations: extracted.operations}
		findings := checkPostgresUnit(migration, newPostgresRegistry())
		found := false
		for _, finding := range findings {
			if finding.RuleID() != "migration-concurrent-in-transaction" {
				continue
			}
			found = true
			message := finding.String("message")
			for _, clause := range []string{"IF NOT EXISTS", "IF EXISTS"} {
				if strings.Contains(message, clause) != (clause == sample.clause) {
					t.Errorf("%s: wrong advice %q", sample.query, message)
				}
			}
		}
		if !found {
			t.Errorf("%s: missing transaction warning, got %v", sample.query, ruleIDs(findings))
		}
	}
}

func TestTruncateRollbackEvidence(t *testing.T) {
	for _, sample := range []struct {
		query    string
		warnings int
	}{
		{"BEGIN; TRUNCATE orders; ROLLBACK", 0},
		{"BEGIN; SAVEPOINT s; TRUNCATE orders; ROLLBACK TO s; COMMIT", 0},
		{"BEGIN; SAVEPOINT s; TRUNCATE orders; SAVEPOINT s; RELEASE s; ROLLBACK TO s; COMMIT", 0},
		{"BEGIN; SAVEPOINT s; TRUNCATE orders; ROLLBACK TO s; TRUNCATE users; ROLLBACK TO s; COMMIT", 0},
		{"BEGIN; TRUNCATE orders; SAVEPOINT s; ROLLBACK TO s; COMMIT", 1},
		{"BEGIN; SAVEPOINT s; TRUNCATE orders; RELEASE s; COMMIT", 1},
		{"BEGIN; SAVEPOINT s; TRUNCATE orders; SAVEPOINT s; ROLLBACK TO s; COMMIT", 1},
		{"BEGIN; TRUNCATE orders; ROLLBACK TO unknown_point", 1},
		{"BEGIN; SAVEPOINT s; TRUNCATE orders; ROLLBACK TO s; TRUNCATE orders; COMMIT", 1},
		{"BEGIN; TRUNCATE orders; COMMIT; BEGIN; ROLLBACK", 1},
		{"TRUNCATE orders; ROLLBACK", 1},
		{"BEGIN; TRUNCATE orders; ROLLBACK AND CHAIN; TRUNCATE users; COMMIT", 1},
	} {
		extracted, err := extractSQLText(sample.query, "postgres", "truncation.sql")
		if err != nil {
			t.Fatal(err)
		}
		annotateUnit(extracted.operations, false, "postgres")
		migration := &unit{framework: "sql", dialect: "postgres", operations: extracted.operations}
		warnings := 0
		for _, finding := range checkPostgresUnit(migration, newPostgresRegistry()) {
			switch finding.RuleID() {
			case "migration-breaking-drop":
				warnings++
			case "migration-missing-lock-timeout":
			default:
				t.Errorf("%s: unexpected %s", sample.query, finding.RuleID())
			}
		}
		if warnings != sample.warnings {
			t.Errorf("%s: got %d data-loss warnings, want %d", sample.query, warnings, sample.warnings)
		}
	}
}

func TestTruncateRollbackNeedsKnownTransaction(t *testing.T) {
	for _, sample := range []struct {
		framework, query string
		dataLoss         bool
	}{
		{"drizzle", "TRUNCATE orders; ROLLBACK;", false},
		{"drizzle", "COMMIT; TRUNCATE orders; ROLLBACK;", true},
		{"typeorm", "TRUNCATE orders; ROLLBACK;", true},
	} {
		extracted, err := extractSQLText(sample.query, "postgres", "wrapped.sql")
		if err != nil {
			t.Fatal(err)
		}
		annotateUnit(extracted.operations, true, "postgres")
		migration := &unit{framework: sample.framework, dialect: "postgres", operations: extracted.operations}
		ids := ruleIDs(checkPostgresUnit(migration, newPostgresRegistry()))
		if !slices.Contains(ids, "migration-missing-lock-timeout") || slices.Contains(ids, "migration-breaking-drop") != sample.dataLoss {
			t.Errorf("%s %s: got %v", sample.framework, sample.query, ids)
		}
	}
}

func TestPostgresDDLOnExistingTables(t *testing.T) {
	const (
		rewrite = "migration-table-rewrite-command"
		lock    = "migration-table-access-exclusive-lock"
		drop    = "migration-breaking-drop"
	)
	for _, sample := range []struct{ query, rule string }{
		{"ALTER TABLE orders ADD CONSTRAINT nn NOT NULL email", "migration-set-not-null-scan"},
		{"ALTER TABLE orders ADD CONSTRAINT nn NOT NULL email NOT VALID", ""},
		{"ALTER TABLE orders ADD CONSTRAINT ex EXCLUDE USING gist (id WITH =)", "migration-constraint-without-index"},
		{"ALTER TABLE orders SET UNLOGGED", rewrite},
		{"ALTER TABLE orders SET LOGGED", rewrite},
		{"ALTER TABLE orders SET TABLESPACE fast", rewrite},
		{"ALTER TABLE orders SET ACCESS METHOD heap", rewrite},
		{"ALTER TABLE orders ALTER COLUMN total SET EXPRESSION AS (price * quantity)", rewrite},
		{"ALTER TABLE orders ALTER COLUMN total SET DEFAULT 5", ""},
		{"ALTER TABLE orders DETACH PARTITION older", lock},
		{"ALTER TABLE orders DETACH PARTITION older CONCURRENTLY", ""},
		{"REFRESH MATERIALIZED VIEW monthly", lock},
		{"REFRESH MATERIALIZED VIEW CONCURRENTLY monthly", ""},
		{"CREATE MATERIALIZED VIEW monthly AS SELECT 1; REFRESH MATERIALIZED VIEW monthly", ""},
		{"TRUNCATE TABLE orders", drop},
		{"CREATE TABLE orders (id int); TRUNCATE TABLE orders", ""},
		{"CREATE TABLE orders (id int); ALTER TABLE orders SET UNLOGGED", ""},
		{"DROP SCHEMA archive CASCADE", drop},
		{"DROP SCHEMA archive RESTRICT", ""},
	} {
		extracted, err := extractSQLText("SET lock_timeout = '1s'; "+sample.query+";", "postgres", "ddl.sql")
		if err != nil {
			t.Fatal(err)
		}
		annotateUnit(extracted.operations, false, "postgres")
		migration := &unit{framework: "sql", dialect: "postgres", operations: extracted.operations}
		ids := ruleIDs(checkPostgresUnit(migration, newPostgresRegistry()))
		var want []string
		if sample.rule != "" {
			want = []string{sample.rule}
		}
		if !slices.Equal(ids, want) {
			t.Errorf("%s: got %v, want %v", sample.query, ids, want)
		}
	}
}
