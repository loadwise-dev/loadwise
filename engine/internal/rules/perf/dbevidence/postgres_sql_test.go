package dbevidence

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

func kindsOf(statements []PostgresStatement) string {
	kinds := []string{}
	for _, statement := range statements {
		if statement.Kind == nil {
			kinds = append(kinds, "-")
		} else {
			kinds = append(kinds, *statement.Kind)
		}
	}
	return strings.Join(kinds, " ")
}

func TestPostgresStatementsSplitAndClassify(t *testing.T) {
	tag := "$" + strings.Repeat("part", 25) + "$"
	for script, want := range map[string]string{
		"SELECT " + tag + "left; right" + tag + "; SELECT 1;":                                                       "SelectStmt SelectStmt",
		"DO $$ BEGIN PERFORM 1; RAISE NOTICE 'a;b'; END $$;\nSELECT 1;":                                             "DoStmt SelectStmt",
		"SELECT E'it\\'s;'; -- trailing; comment\nSELECT $tag$;$tag$; /* a; b */ SELECT 3;":                         "SelectStmt SelectStmt SelectStmt",
		"ALTER TABLE t RENAME COLUMN a TO b; ALTER TABLE t RENAME TO u; DROP TABLE t":                               "RenameStmt RenameStmt DropStmt",
		"CREATE FUNCTION f(begin date) RETURNS date LANGUAGE sql AS $$ SELECT $1 $$; SELECT 1":                      "CreateFunctionStmt SelectStmt",
		"CREATE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT CASE WHEN true THEN 1 END; END; SELECT 2": "CreateFunctionStmt SelectStmt",
	} {
		if got := kindsOf(PostgresStatements(script)); got != want {
			t.Errorf("%q: got %s, want %s", script, got, want)
		}
	}
}

func TestPostgresSyntaxErrorsStayPerStatement(t *testing.T) {
	script, err := os.ReadFile("../../../../../test/performance/fixtures/sql/syntax-error-middle.sql")
	if err != nil {
		t.Fatal(err)
	}
	statements := PostgresStatements(strings.ReplaceAll(string(script), "\r\n", "\n"))
	if got := kindsOf(statements); got != "IndexStmt - IndexStmt" {
		t.Fatalf("got %s", got)
	}
	if failure := statements[1].Error; failure == nil || failure.Line != 2 || !strings.Contains(failure.Message, "syntax error") || statements[2].Line != 3 {
		t.Errorf("got %+v line %d", failure, statements[2].Line)
	}
	for sql, column := range map[string]int{"SELECT '😀😀', FROM orders": 16, "SELECT '😀😀',\nFROM orders": 1} {
		if failure := PostgresStatements(sql)[0].Error; failure == nil || failure.Column != column {
			t.Errorf("%q: got %+v, want column %d", sql, failure, column)
		}
	}
}

func TestPostgresExplainCandidates(t *testing.T) {
	for sql, want := range map[string]ExplainCandidate{
		"SELECT 1":                                              {},
		"SELECT * INTO copy FROM t":                             {HasInto: true},
		"SELECT 1 INTO copy UNION SELECT 2":                     {HasInto: true},
		"SELECT * FROM t FOR UPDATE":                            {HasLockingClause: true},
		"SELECT * FROM (SELECT 1 FOR SHARE) x":                  {HasLockingClause: true},
		"WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d": {HasDataModifyingCte: true},
		"DELETE FROM t":                                         {},
	} {
		got := PostgresExplainCandidate(sql)
		if got.Error != nil || got.HasInto != want.HasInto || got.HasLockingClause != want.HasLockingClause || got.HasDataModifyingCte != want.HasDataModifyingCte {
			t.Errorf("%q: got %+v", sql, got)
		}
	}
	// libpg-query treats a lone CR as a line ending, even if the splitter kept one chunk.
	for _, sql := range []string{"SELECT 1; SELECT 2", "SELECT 1 -- end\r; SELECT 2", "SELECT FROM WHERE", ""} {
		if got := PostgresExplainCandidate(sql); got.Error == nil {
			t.Errorf("%q: accepted as %+v", sql, got)
		}
	}
}

func TestSQLiteStatementsNameOnlyUnaliasedFilteredTables(t *testing.T) {
	for sql, want := range map[string]string{
		"SELECT * FROM T WHERE a = 1":                        "t",
		`SELECT * FROM "big" WHERE a = 1`:                    "big",
		"SELECT * FROM [t] WHERE a = 1":                      "t",
		"SELECT * FROM main.T WHERE a = 1":                   "t",
		`SELECT * FROM [MAIN] . "T" WHERE a = 1`:             "t",
		"SELECT * FROM temp.t WHERE a = 1":                   "",
		"SELECT * FROM main.t AS u WHERE a = 1":              "",
		"SELECT * FROM main.t, big WHERE a = 1":              "",
		"WITH t AS (SELECT 1) SELECT * FROM main.t WHERE a":  "t",
		"SELECT * FROM t AS u WHERE a = 1":                   "",
		"SELECT t.a FROM t WHERE a = 1":                      "t",
		"SELECT t, a FROM t WHERE a = 1":                     "t",
		"SELECT (SELECT 1 FROM t WHERE 1) FROM big WHERE a":  "big",
		"SELECT * FROM t, big WHERE t.a = 1":                 "",
		"WITH t AS (SELECT 1 a) SELECT * FROM t WHERE a = 1": "",
	} {
		statements := SQLiteStatements(sql)
		if len(statements) != 1 || statements[0].FilteredTable != want {
			t.Errorf("%q: got %+v, want %q", sql, statements, want)
		}
	}
}

func TestPostgresSplitterKeepsRoutineBodiesAndSplitsTransactions(t *testing.T) {
	routine := "CREATE OR REPLACE FUNCTION sign_of(value int) RETURNS int LANGUAGE sql\nBEGIN ATOMIC\n  SELECT CASE WHEN value > 0 THEN 1 ELSE 0 END;\n  SELECT 2;\nEND"
	procedure := "CREATE PROCEDURE touch() LANGUAGE sql BEGIN ATOMIC UPDATE t SET n = n + 1; END"
	for script, want := range map[string][]string{
		routine + ";\n" + procedure + ";\nCREATE TABLE t (id int);":                {routine, procedure, "CREATE TABLE t (id int)"},
		"BEGIN; CREATE TABLE begin_log (id int); END; SELECT 1;":                   {"BEGIN", "CREATE TABLE begin_log (id int)", "END", "SELECT 1"},
		"SELECT E'a\\';b', $x$ ; $x$ /* outer /* inner ; */ still ; */; SELECT 2;": {"SELECT E'a\\';b', $x$ ; $x$ /* outer /* inner ; */ still ; */", "SELECT 2"},
	} {
		got := []string{}
		for _, statement := range PostgresStatements(script) {
			got = append(got, statement.Text)
		}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%q: got %q", script, got)
		}
	}
}

func TestPostgresMigrationFixtures(t *testing.T) {
	for name, want := range map[string]string{
		"prisma-migration.sql":  "CreateStmt:2 IndexStmt:9 AlterTableStmt",
		"drizzle-migration.sql": "CreateStmt:1 AlterTableStmt:6 IndexStmt:7",
		"arabic.sql":            "InsertStmt:2 -:3 IndexStmt:4",
	} {
		script, err := os.ReadFile("../../../../../test/performance/fixtures/sql/" + name)
		if err != nil {
			t.Fatal(err)
		}
		statements := PostgresStatements(strings.ReplaceAll(string(script), "\r\n", "\n"))
		kinds := strings.Fields(kindsOf(statements))
		for index, expected := range strings.Fields(want) {
			kind, line, pinned := strings.Cut(expected, ":")
			if index >= len(kinds) || kinds[index] != kind || pinned && strconv.Itoa(statements[index].Line) != line {
				t.Errorf("%s: got %v at line %d, want %s", name, kinds, statements[index].Line, expected)
			}
		}
	}
}
