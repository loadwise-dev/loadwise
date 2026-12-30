package migrations

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func ddlFinding(t *testing.T, dialect, query, ruleID string) *rule.Finding {
	t.Helper()
	extracted, err := extractSQLText(query, dialect, "changes.sql")
	if err != nil {
		t.Fatal(err)
	}
	annotateUnit(extracted.operations, false, dialect)
	migration := &unit{framework: "sql", dialect: dialect, operations: extracted.operations}
	var findings []*rule.Finding
	if dialect == "mysql" {
		findings = checkMysqlUnit(migration)
	} else {
		findings = checkPostgresUnit(migration, newPostgresRegistry())
	}
	var result *rule.Finding
	for _, finding := range findings {
		if finding.RuleID() == ruleID {
			if result != nil {
				t.Fatalf("%s: duplicate %s", query, ruleID)
			}
			result = finding
		}
	}
	return result
}

func TestNotNullAddedWithNullDefault(t *testing.T) {
	const add = "ALTER TABLE orders ADD COLUMN tag text "
	const ruleID = "migration-not-null-without-default"
	for _, query := range []string{add + "NOT NULL DEFAULT NULL", add + "DEFAULT (NULL) NOT NULL"} {
		finding := ddlFinding(t, "postgres", query, ruleID)
		if finding == nil || !strings.Contains(finding.String("message"), "DEFAULT NULL") {
			t.Errorf("%s: expected warning about DEFAULT NULL", query)
		}
	}
	for _, query := range []string{
		add + "NOT NULL DEFAULT 'NULL'",
		add + "DEFAULT NULL",
		"CREATE TABLE orders (id int); " + add + "NOT NULL DEFAULT NULL",
		"ALTER TABLE orders ADD COLUMN id bigint GENERATED ALWAYS AS IDENTITY",
	} {
		if finding := ddlFinding(t, "postgres", query, ruleID); finding != nil {
			t.Errorf("%s: unexpected warning %s", query, finding.String("message"))
		}
	}
}

func TestExplicitMysqlLockOptions(t *testing.T) {
	const alter = "ALTER TABLE orders ADD COLUMN note int"
	const index = "CREATE INDEX idx ON orders (id)"
	const ruleID = "migration-mysql-lock-unspecified"
	for _, sample := range []struct{ query, option string }{
		{alter + ", ALGORITHM=INPLACE, LOCK=SHARED", "LOCK=SHARED"},
		{index + " LOCK=EXCLUSIVE", "LOCK=EXCLUSIVE"},
		{alter + ", ADD COLUMN tax int, ALGORITHM=INPLACE", "ALGORITHM=INPLACE"},
		{index + " ALGORITHM=DEFAULT LOCK=DEFAULT", "LOCK=DEFAULT"},
		{alter + ", LOCK=SHARED", "LOCK=SHARED"},
	} {
		finding := ddlFinding(t, "mysql", sample.query, ruleID)
		if finding == nil {
			t.Errorf("%s: missing lock warning", sample.query)
			continue
		}
		message := finding.String("message")
		if strings.Contains(message, "does not state") || !strings.Contains(message, sample.option) {
			t.Errorf("%s: wrong lock explanation %q", sample.query, message)
		}
		example, _ := finding.Get("example")
		after := example.(*rule.Object).String("after")
		if strings.Count(after, "ALGORITHM=") != 1 || strings.Count(after, "LOCK=") != 1 || !strings.Contains(after, "LOCK=NONE") {
			t.Errorf("%s: invalid lock advice %q", sample.query, after)
		}
	}
	for _, query := range []string{
		alter + ", ALGORITHM=INSTANT", index + " ALGORITHM=INPLACE LOCK=NONE",
		alter + ", ALGORITHM=COPY, LOCK=EXCLUSIVE", "CREATE TABLE orders (id int); " + alter,
	} {
		if finding := ddlFinding(t, "mysql", query, ruleID); finding != nil {
			t.Errorf("%s: unexpected lock warning %s", query, finding.String("message"))
		}
	}
}

func TestConcurrentIndexAdviceHonorsSqlComments(t *testing.T) {
	for _, sample := range []struct{ query, exact string }{
		{"CREATE /* keep */ INDEX idx ON orders (id)", ""},
		{"CREATE INDEX -- keep\n idx ON orders (id)", ""},
		{"CREATE UNIQUE INDEX idx ON orders (id)", "CREATE UNIQUE INDEX CONCURRENTLY idx ON orders (id)"},
	} {
		finding := ddlFinding(t, "postgres", sample.query, "migration-index-not-concurrent")
		if finding == nil {
			t.Errorf("%s: missing CREATE INDEX warning", sample.query)
			continue
		}
		example, _ := finding.Get("example")
		after := example.(*rule.Object).String("after")
		if !strings.Contains(after, "CONCURRENTLY") || sample.exact == "" && strings.HasPrefix(after, "CREATE") ||
			sample.exact != "" && after != sample.exact {
			t.Errorf("%s: wrong concurrent index advice %q", sample.query, after)
		}
	}
}

func TestFirstLockAfterTimeoutExpires(t *testing.T) {
	const protected = "ALTER TABLE customers ADD COLUMN note text;"
	const unprotected = "ALTER TABLE orders ADD COLUMN note text; ALTER TABLE logs ADD COLUMN note text;"
	for _, prefix := range []string{
		"LOCK TABLE customers NOWAIT; CREATE INDEX CONCURRENTLY idx ON customers (id);",
		"SET lock_timeout = '1s'; " + protected + " RESET lock_timeout;",
		"BEGIN; SET LOCAL lock_timeout = '1s'; " + protected + " COMMIT;",
		"BEGIN; SAVEPOINT guard; SET LOCAL lock_timeout = '1s'; " + protected + " ROLLBACK TO guard;",
	} {
		finding := ddlFinding(t, "postgres", prefix+unprotected, "migration-missing-lock-timeout")
		if finding == nil || !strings.Contains(finding.String("message"), "orders") {
			t.Errorf("%s: expected first unprotected lock to be on orders", prefix)
		}
	}
}

func BenchmarkMissingLockTimeout(b *testing.B) {
	const operationCount = 1024
	operations := make([]*migrationOperation, operationCount)
	for i := range operations {
		operations[i] = &migrationOperation{Kind: "create-table"}
	}
	migration := &unit{framework: "sql", dialect: "postgres", operations: operations}
	for _, index := range []int{0, operationCount - 1} {
		name := "first"
		if index > 0 {
			name = "last"
		}
		operations[index].Kind = "add-column"
		operations[index].Table = someText("orders")
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if missingLockTimeout(operations, migration) == nil {
					b.Fatal("missing lock warning")
				}
			}
		})
		operations[index].Kind = "create-table"
	}
}
