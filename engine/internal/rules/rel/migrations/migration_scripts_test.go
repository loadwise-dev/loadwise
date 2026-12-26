package migrations

import (
	"slices"
	"testing"
)

func TestPostgresMigrationScripts(t *testing.T) {
	for _, prefix := range []string{
		"\\set ON_ERROR_STOP on\n  \\c orders\n",
		"COPY orders (id) FROM stdin;\r\n1\r\nDROP TABLE ignored;\r\n'\r\n\\.\r\n",
		"SELECT $$\n\\set foo\nCOPY t FROM stdin;\n$$;\n",
		"COPY (SELECT * FROM stdin) TO STDOUT;\n",
		"COPY orders FROM '/tmp/rows';\n",
	} {
		extracted, err := extractSQLText(prefix+"CREATE INDEX i ON orders(id);", "postgres", "dump.sql")
		if err != nil {
			t.Fatal(err)
		}
		annotateUnit(extracted.operations, false, "postgres")
		migration := &unit{framework: "sql", dialect: "postgres", operations: extracted.operations}
		findings := checkPostgresUnit(migration, newPostgresRegistry())
		want := []string{"migration-index-not-concurrent", "migration-missing-lock-timeout"}
		if ids := ruleIDs(findings); !slices.Equal(ids, want) {
			t.Errorf("%q: got %v, want %v", prefix, ids, want)
		}
		position := newSourceText(prefix)
		for _, finding := range findings {
			if findingNumber(finding, "line") != float64(len(position.lineStarts)) || findingNumber(finding, "column") != 1 {
				t.Errorf("wrong index location after %q", prefix)
			}
		}
	}
}

func TestMySQLExecutableComments(t *testing.T) {
	const alter = "ALTER TABLE orders MODIFY total BIGINT"
	for _, sample := range []struct {
		query  string
		active bool
	}{
		{"/*!50000 " + alter + " */;", true},
		{"/*! " + alter + " */;", true},
		{"/* " + alter + " */;", false},
		{"SELECT '/*!50000 " + alter + " */';", false},
		{"-- /*!50000 " + alter + " */\nSELECT 1;", false},
		{"/*!50000 " + alter, false},
	} {
		extracted, err := extractSQLText(sample.query, "mysql", "dump.sql")
		if err != nil {
			t.Fatal(err)
		}
		annotateUnit(extracted.operations, false, "mysql")
		migration := &unit{framework: "sql", dialect: "mysql", operations: extracted.operations}
		ids := ruleIDs(checkMysqlUnit(migration))
		if slices.Contains(ids, "migration-mysql-table-copy") != sample.active {
			t.Errorf("%q: got %v, expected active=%v", sample.query, ids, sample.active)
		}
	}
}
