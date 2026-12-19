package ormpool

import "testing"

func TestIdQuery(t *testing.T) {
	matching := []string{
		"SELECT LAST_INSERT_ID()",
		"  select last_insert_id ( ) ;",
		"SELECT LAST_INSERT_ID() AS id",
		"SELECT LAST_INSERT_ID() `id`;",
		"select last_insert_id() 'id'",
	}
	for _, query := range matching {
		if !idQuery.Test(query) {
			t.Errorf("idQuery must match %q", query)
		}
	}
	rejected := []string{"SELECT LAST_INSERT_ID() + 1", "SELECT id FROM t", "SELECT LAST_INSERT_ID() FROM t"}
	for _, query := range rejected {
		if idQuery.Test(query) {
			t.Errorf("idQuery must not match %q", query)
		}
	}
}

func TestInsertText(t *testing.T) {
	if !insertText.Test("  INSERT INTO t VALUES (1)") || insertText.Test("insertion") {
		t.Error("insertText must need whitespace after the keyword")
	}
}

func TestUnfilteredSqlOperation(t *testing.T) {
	cases := []struct {
		text     string
		mysql    bool
		expected string
	}{
		{"DELETE FROM sessions", false, "delete"},
		{"delete from sessions where id = 1", false, ""},
		{"UPDATE users SET active = false", false, "update"},
		{"UPDATE OR IGNORE users SET active = 0", false, "update"},
		{"UPDATE users SET active = false LIMIT 10", true, ""},
		{"SELECT 1; DELETE FROM t", false, "delete"},
		{"DELETE FROM t WHERE id IN (SELECT 1)", false, ""},
		{"WITH recent AS (SELECT 1 WHERE true) DELETE FROM t", false, "delete"},
		{"DELETE FROM t -- WHERE x", false, "delete"},
		{"DELETE FROM t /* where */", false, "delete"},
		{"DELETE FROM t WHERE note = '$$ x $$'", false, ""},
		{"DELETE FROM t WHERE note = 'it\\'s'", true, ""},
		{"SELECT 'where' FROM t; UPDATE t SET a = 1", false, "update"},
	}
	for _, testCase := range cases {
		if actual := unfilteredSqlOperation(testCase.text, testCase.mysql); actual != testCase.expected {
			t.Errorf("unfilteredSqlOperation(%q, %v) = %q, want %q", testCase.text, testCase.mysql, actual, testCase.expected)
		}
	}
}

func TestSeedOrMigrationPath(t *testing.T) {
	matching := []string{"/app/db/seeds/users.ts", "/app/src/migrations/1.js", "/app/scripts/run-seed.ts", "/app/db/add-migration.mts"}
	for _, path := range matching {
		if !seedOrMigrationPath.Test(path) {
			t.Errorf("seedOrMigrationPath must match %q", path)
		}
	}
	if seedOrMigrationPath.Test("/app/src/users.ts") {
		t.Error("seedOrMigrationPath must not match an ordinary source")
	}
}

func TestPostgresJsValueSlot(t *testing.T) {
	if !postgresJsValueSlot.Test("UPDATE t SET a =") || !postgresJsValueSlot.Test("UPDATE t SET") || postgresJsValueSlot.Test("DELETE FROM t WHERE id IN ") {
		t.Error("postgresJsValueSlot must accept value slots after = or SET only")
	}
}
