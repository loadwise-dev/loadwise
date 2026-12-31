package dbevidence

import (
	"reflect"
	"testing"
)

func TestMySQLQueriesMarkOnlySelects(t *testing.T) {
	got := MySQLQueries("# note\nSELECT ';';\n  WITH a AS (SELECT 1) DELETE FROM a; WITH a AS (SELECT 1) SELECT * FROM a; `SELECT` 1")
	want := []MySQLQuery{
		{Text: "SELECT ';'", Line: 2, Column: 1, Select: true},
		{Text: "WITH a AS (SELECT 1) DELETE FROM a", Line: 3, Column: 3},
		{Text: "WITH a AS (SELECT 1) SELECT * FROM a", Line: 3, Column: 39, Select: true},
		{Text: "`SELECT` 1", Line: 3, Column: 77},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestMySQLExplainRefusals(t *testing.T) {
	for sql, want := range map[string]string{
		"SELECT 1;":                         "",
		"SELECT delimiter FROM t":           "",
		"SELECT 1,\ndelimiter_x":            "",
		" \n ":                              "EXPLAIN needs a statement.",
		"SELECT /*!40001 x */ 1":            "Executable comments are not explained.",
		"SELECT /*m! x */ 1":                "Executable comments are not explained.",
		"SELECT 1;\u2028\u00a0Delimiter //": "DELIMITER directives are not allowed in EXPLAIN.",
		"SELECT 1,\rdelimiter":              "DELIMITER directives are not allowed in EXPLAIN.",
		"SELECT 1; DROP TABLE t":            "Expected one statement, found 2.",
		"-- only a comment":                 "Expected one statement, found 0.",
		"UPDATE t SET a = 1":                "Only SELECT statements are explained on MySQL.",
	} {
		if got := MySQLExplainRefusal(sql); got != want {
			t.Errorf("MySQLExplainRefusal(%q) = %q, want %q", sql, got, want)
		}
	}
}

func TestMySQLAliasesResolvePlanNames(t *testing.T) {
	public := "public"
	orders := &mysqlTableName{Name: "orders"}
	for sql, want := range map[string]*mysqlTableName{
		"SELECT o.id FROM orders o":                                        orders,
		"SELECT o.id FROM `public`.`orders` AS o":                          {Schema: &public, Name: "orders"},
		"SELECT o.id FROM customers c, orders o":                           orders,
		"SELECT o.id FROM customers c JOIN orders AS o ON 1":               orders,
		"SELECT o.id FROM orders o UNION SELECT o.id FROM orders o":        orders,
		"SELECT o.id FROM customers o UNION SELECT o.id FROM orders o":     nil,
		"SELECT o.id FROM orders o UNION SELECT o.id FROM public.orders o": nil,
		"SELECT id FROM orders WHERE status = 'paid'":                      {Name: "o"},
	} {
		if got := mysqlTableAliases(sql).resolve("o"); !reflect.DeepEqual(got, want) {
			t.Errorf("aliases of %q resolve o to %#v, want %#v", sql, got, want)
		}
	}
}
