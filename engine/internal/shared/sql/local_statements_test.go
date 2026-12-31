package sql

import (
	"reflect"
	"testing"
)

func TestSqliteStatementsKeepTriggerBodiesAndQuotedSemicolons(t *testing.T) {
	statements := SqliteStatements("-- c; c\n  SELECT ';' /* ; */;\nCREATE TEMP TRIGGER g AFTER INSERT ON t BEGIN SELECT 1; SELECT CASE 1 WHEN 1 THEN 2 END; END;\nWITH x AS (SELECT 1) DELETE FROM t; SELECT [a;b]")
	want := []ScriptStatement{
		{Text: "SELECT ';' /* ; */", Line: 2, Column: 3, Select: true},
		{Text: "CREATE TEMP TRIGGER g AFTER INSERT ON t BEGIN SELECT 1; SELECT CASE 1 WHEN 1 THEN 2 END; END", Line: 3, Column: 1},
		{Text: "WITH x AS (SELECT 1) DELETE FROM t", Line: 4, Column: 1},
		{Text: "SELECT [a;b]", Line: 4, Column: 37, Select: true},
	}
	if !reflect.DeepEqual(statements, want) {
		t.Fatalf("got %#v", statements)
	}
}

func TestSQLServerStatementsSplitSemicolonlessBlocks(t *testing.T) {
	code := []string{}
	for _, statement := range SQLServerStatements("BEGIN SELECT CASE WHEN 1 = 1 THEN 1 ELSE 0 END; END SELECT 2;") {
		code = append(code, statement.Code)
	}
	if want := []string{"BEGIN", "SELECT CASE WHEN 1 = 1 THEN 1 ELSE 0 END", "END", "SELECT 2"}; !reflect.DeepEqual(code, want) {
		t.Fatalf("got %q", code)
	}
}
