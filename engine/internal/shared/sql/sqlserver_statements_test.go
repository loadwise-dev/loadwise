package sql

import (
	"strings"
	"testing"
)

func TestSQLServerStatementBoundaries(t *testing.T) {
	parts := []string{
		"SET QUOTED_IDENTIFIER ON",
		"CREATE TABLE dbo.fresh ([)] int, [flag] AS CASE WHEN [)] = 0 THEN '(' ELSE 'a' END )",
		"CREATE INDEX [CREATE] ON dbo.fresh([)])\r\n  INCLUDE (flag) -- CREATE",
		"CREATE INDEX [é] ON dbo.orders(id)\r\n  WHERE [note] <> 'CREATE INDEX' WITH (ONLINE = ON)",
		"ROLLBACK",
	}
	script := strings.Join(parts, "\r\n  ") + "\r\nGO\r\nCREATE INDEX other_idx ON orders(id);"
	statements := SQLServerStatements(script)
	if len(statements) != len(parts)+1 {
		t.Fatalf("unexpected statements: %+v", statements)
	}
	for i, part := range parts {
		if got := statements[i]; got.Text != part || got.Batch != 0 || got.Offset != strings.Index(script, part) {
			t.Errorf("statement %d = %+v, want %q in first batch", i, got, part)
		}
	}
	if last := statements[len(parts)]; last.Batch != 1 || last.Code != "CREATE INDEX other_idx ON orders(id)" {
		t.Errorf("wrong statement after GO: %+v", last)
	}
}
