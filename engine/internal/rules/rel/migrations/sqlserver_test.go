package migrations

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

const sqlServerOfflineIndex = "migration-sqlserver-offline-index"

func TestMigrationRegistryMatchesCLI(t *testing.T) {
	want := slices.Clone(migrationRules)
	slices.Sort(want)
	if registered := rule.PortedUnits()[unitID]; !slices.Equal(registered, want) {
		t.Fatalf("registered migration rules = %v, want %v", registered, want)
	}
}

func TestSQLServerDirectReplay(t *testing.T) {
	direct := rule.DirectFor("rel", "checkSqlServerUnit")
	if direct == nil || !slices.Equal(direct.Rules, []string{"migration-breaking-drop", sqlServerOfflineIndex}) {
		t.Fatalf("missing SQL Server replay entry: %+v", direct)
	}
	const target = "/project/migrations/index.sql"
	call := &rule.DirectCall{
		Entry: direct.Entry, Checker: direct.Checker, Target: target, OriginalTarget: target,
		Files: map[string]string{target: "CREATE TABLE fresh (id int); CREATE INDEX a ON fresh(id);\n" +
			"CREATE INDEX b ON existing(id); CREATE INDEX c ON existing(id) WITH (ONLINE = ON);"},
		Arguments: map[string]json.RawMessage{
			"extraction":  json.RawMessage(`"extractSqlText"`),
			"dialect":     json.RawMessage(`"sqlserver"`),
			"unitDialect": json.RawMessage(`"sqlserver"`),
			"framework":   json.RawMessage(`"sql"`),
			"annotation":  json.RawMessage(`{"dialect":"sqlserver","inTransaction":false}`),
		},
	}
	findings, err := direct.Run(call)
	if err != nil || !slices.Equal(ruleIDs(findings), []string{sqlServerOfflineIndex}) || findingNumber(findings[0], "line") != 2 {
		t.Fatalf("SQL Server replay = %v, %v", findings, err)
	}
	delete(call.Arguments, "annotation")
	if _, err := direct.Run(call); err == nil {
		t.Fatal("incomplete SQL Server replay was accepted")
	}
}

func TestSQLServerSemicolonlessMigrations(t *testing.T) {
	// The unknown database invalidates early. Rolling back the distributed transaction
	// must invalidate u while leaving the earlier t and the later committed w intact.
	variableRollback := func(terminator string) string {
		return `CREATE TABLE early (id INT);
USE @name;
CREATE INDEX a ON early(id);
CREATE TABLE t (id INT);
` + strings.Join([]string{
			"BEGIN DISTRIBUTED TRAN @tran WITH MARK 'it''s'",
			"CREATE TABLE u (id INT)",
			"ROLLBACK TRAN @tran",
			"CREATE INDEX b ON u(id);",
		}, terminator+"\n") + `
BEGIN TRANSACTION [outer one] WITH MARK
CREATE TABLE v (id INT);
SAVE TRANSACTION @point;
ROLLBACK WORK;
CREATE INDEX c ON v(id);
BEGIN TRAN
CREATE TABLE w (id INT);
COMMIT WITH (DELAYED_DURABILITY = ON);
ROLLBACK;
CREATE INDEX d ON w(id);
CREATE INDEX e ON t(id);`
	}
	for _, sample := range []struct {
		name   string
		script string
		lines  []float64
	}{
		{"variable rollback with semicolons", variableRollback(";"), []float64{3, 8, 13}},
		{"variable rollback without semicolons", variableRollback(""), []float64{3, 8, 13}},
		{"mixed indexes", `SET ANSI_NULLS ON
CREATE TABLE dbo.fresh (id int)
CREATE INDEX fresh_idx ON dbo.fresh(id)
CREATE UNIQUE NONCLUSTERED INDEX old_idx ON dbo.orders(id)
  INCLUDE ([CREATE]) WHERE [note] <> 'CREATE INDEX'
/* CREATE INDEX nested /* comment */ ON dbo.fake(id) */
create index online_idx on dbo.orders(id)
  WITH (ONLINE = ON)
CREATE INDEX offline_idx ON dbo.orders(id) WITH (ONLINE = OFF)`, []float64{4, 9}},
		{"rollback", `BEGIN TRANSACTION
CREATE TABLE dbo.orders (id int)
ROLLBACK
CREATE INDEX old_idx ON dbo.orders(id)`, []float64{4}},
		{"branch", `BEGIN TRY
CREATE TABLE dbo.orders (id int)
END TRY
BEGIN CATCH
CREATE INDEX old_idx ON dbo.orders(id)
END CATCH`, []float64{5}},
		{"module and quoted text", `CREATE OR ALTER PROCEDURE later AS
CREATE INDEX deferred ON dbo.orders(id)
GO
SET QUOTED_IDENTIFIER ON
CREATE INDEX [CREATE] ON dbo.orders(id)
  WHERE [note] = 'CREATE INDEX fake ON dbo.orders(id)'
  WITH (ONLINE = ON)`, nil},
		{"computed column", `CREATE TABLE dbo.fresh (id int, flag AS CASE WHEN id = 0 THEN 1 ELSE 0 END )
CREATE INDEX fresh_idx ON dbo.fresh(id)
CREATE INDEX old_idx ON dbo.orders(id)`, []float64{3}},
	} {
		t.Run(sample.name, func(t *testing.T) {
			extracted, err := extractSQLText(sample.script, "sqlserver", "index.sql")
			if err != nil {
				t.Fatal(err)
			}
			annotateUnit(extracted.operations, false, "sqlserver")
			findings := checkSqlServerUnit(&unit{framework: "sql", dialect: "sqlserver", operations: extracted.operations})
			var lines []float64
			for _, finding := range findings {
				lines = append(lines, findingNumber(finding, "line"))
			}
			if !slices.Equal(lines, sample.lines) {
				t.Errorf("offline indexes reported on lines %v, want %v", lines, sample.lines)
			}
		})
	}
}
