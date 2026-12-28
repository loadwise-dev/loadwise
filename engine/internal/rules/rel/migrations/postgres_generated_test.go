package migrations

import (
	"slices"
	"testing"
)

func TestGeneratedColumnRewrite(t *testing.T) {
	for _, kind := range []string{"STORED", "VIRTUAL", "", "VIRTUAL NOT NULL"} {
		query := "ALTER TABLE orders ADD COLUMN price int GENERATED ALWAYS AS (total * 90) " + kind + ";"
		extracted, err := extractSQLText(query, "postgres", "price.sql")
		if err != nil {
			t.Fatal(err)
		}
		if len(extracted.operations) != 1 || extracted.operations[0].Kind != "add-column" {
			t.Fatalf("failed to parse %q", query)
		}
		annotateUnit(extracted.operations, false, "postgres")
		migration := &unit{framework: "sql", dialect: "postgres", operations: extracted.operations}
		ids := ruleIDs(checkPostgresUnit(migration, newPostgresRegistry()))
		if slices.Contains(ids, "migration-volatile-default") != (kind == "STORED") || slices.Contains(ids, "migration-not-null-without-default") {
			t.Errorf("%q: unexpected rewrite verdict in %v", query, ids)
		}
	}
}
