package sql

import (
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func TestFindLineIndex(t *testing.T) {
	starts := []int{0, 5, 9}
	for offset, want := range map[int]int{0: 0, 4: 0, 5: 1, 8: 1, 9: 2, 100: 2} {
		if got := FindLineIndex(starts, offset); got != want {
			t.Errorf("FindLineIndex(%d) = %d, want %d", offset, got, want)
		}
	}
}

func TestPositionsUseUtf16Columns(t *testing.T) {
	text := "a\n\U0001F600b\nc"
	index := createPositionIndex(text)
	// byte offset of "b": 2 + 4
	if got := index.fromByteOffset(6); got != (model.SourcePosition{Line: 2, Column: 3}) {
		t.Errorf("got %+v", got)
	}
	if got := index.fromByteOffset(1000); got != (model.SourcePosition{Line: 3, Column: 2}) {
		t.Errorf("got %+v", got)
	}
	if got := positionInTemplate(model.SourcePosition{Line: 3, Column: 10}, "ab\ncd", 4); got != (model.SourcePosition{Line: 4, Column: 2}) {
		t.Errorf("got %+v", got)
	}
}

func TestMysqlStatements(t *testing.T) {
	text := "ALTER TABLE `db`.`users` ADD COLUMN age INT NOT NULL, ALGORITHM=INPLACE;\nDELIMITER //\nDROP TABLE IF EXISTS a, b//\nRENAME TABLE x TO y;"
	statements := parseMysqlStatements(text)
	if len(statements) != 3 {
		t.Fatalf("got %d statements", len(statements))
	}
	alter := statements[0]
	if alter.Kind != model.StatementKindAlterTable || alter.Table != "users" || *alter.Schema != "db" || *alter.Algorithm != "INPLACE" {
		t.Errorf("alter: %+v", alter.RecognizedStatement)
	}
	if len(alter.Actions) != 1 || alter.Actions[0].Type != model.AlterActionAddColumn || !alter.Actions[0].NotNull || *alter.Actions[0].Column != "age" {
		t.Errorf("actions: %+v", alter.Actions)
	}
	if statements[1].Kind != model.StatementKindDropTable || len(statements[1].Tables) != 2 || statements[1].Line != 3 {
		t.Errorf("drop: %+v", statements[1])
	}
	if statements[2].Kind != model.StatementKindRenameTable || statements[2].Text != "RENAME TABLE x TO y;" {
		t.Errorf("rename: %+v", statements[2])
	}
}

func TestMysqlTokensBackslashAndBacktick(t *testing.T) {
	tokens := tokenizeRange("'a\\'b' `x``y` # c\n w", 0, 20)
	values := []string{}
	for _, token := range tokens {
		values = append(values, token.Value)
	}
	want := []string{"'a\\'b'", "x`y", "w"}
	if !reflect.DeepEqual(values, want) {
		t.Errorf("got %q, want %q", values, want)
	}
}

func TestSplitStatementsPostgres(t *testing.T) {
	text := "select 'a;b'; create function f() returns int begin atomic select 1; select case when true then 1 end; end; $$x;y$$;"
	ranges := splitStatements(text)
	var chunks []string
	for _, statementRange := range ranges {
		chunks = append(chunks, text[statementRange.Start:statementRange.End])
	}
	want := []string{
		"select 'a;b'",
		"create function f() returns int begin atomic select 1; select case when true then 1 end; end",
		"$$x;y$$",
	}
	if !reflect.DeepEqual(chunks, want) {
		t.Errorf("got %q", chunks)
	}
}

func TestSqliteTokens(t *testing.T) {
	cases := map[string]bool{
		"SELECT * FROM t":                        true,
		"SELECT * FROM t LIMIT 1":                false,
		"SELECT * FROM t LIMIT 1, 5":             false,
		"SELECT * FROM t LIMIT -1":               true,
		"SELECT COUNT(*) FROM t":                 false,
		"SELECT MAX(a, b) FROM t":                true,
		"SELECT MAX(a) FROM t":                   false,
		"SELECT 1":                               false,
		"SELECT a FROM t UNION SELECT b FROM u":  true,
		"UPDATE t SET a = 1":                     false,
		"WITH x AS (SELECT 1) SELECT * FROM x":   true,
		"SELECT [a b] FROM t":                    true,
		"SELECT * FROM t LIMIT '3'":              false,
		"SELECT COUNT(*) OVER () FROM t":         true,
		"SELECT * FROM t; SELECT 2":              false,
		"SELECT \"a\"\"b\" FROM t":               true,
		"SELECT * FROM (SELECT 1) LIMIT 0x10":    false,
		"SELECT x FROM t GROUP BY x":             true,
		"SELECT * FROM t WHERE a = (":            false,
		"SELECT CASE WHEN a THEN (1) END FROM t": true,
		"SELECT * FROM t LIMIT (1)":              false,
		"SELECT * FROM t LIMIT 1 OFFSET 5":       false,
		"SELECT * FROM t LIMIT 1e3":              false,
		"SELECT * FROM t LIMIT 1.5":              true,
	}
	for sql, want := range cases {
		if got := SqliteSelectMayReadMultipleRows(sql); got != want {
			t.Errorf("%q = %v, want %v", sql, got, want)
		}
	}
}

func TestSqliteQuoteBacktracking(t *testing.T) {
	tokens := sqliteTokens(`"ab"" x`)
	if len(tokens) == 0 || tokens[0].identifier != `"ab"` {
		t.Errorf("got %+v", tokens)
	}
	tokens = sqliteTokens(`'abc`)
	if tokens[0].punctuation != "'" {
		t.Errorf("got %+v", tokens)
	}
}

func TestIsSqliteSelect(t *testing.T) {
	for sql, want := range map[string]bool{"SELECT 1": true, "WITH a AS (SELECT 1) INSERT INTO t SELECT 1": false, "WITH a AS (SELECT 1) SELECT 1": true, ")": false} {
		if got := isSqliteSelect(sql); got != want {
			t.Errorf("%q = %v", sql, got)
		}
	}
}

func TestParseStatementsForEnabledScan(t *testing.T) {
	if _, err := os.Stat("../../pgquery/wasm/libpg-query.wasm"); os.IsNotExist(err) {
		t.Skip("run node scripts/go-engine/build.mjs to embed libpg-query.wasm")
	}
	statements := ParseStatementsFor(true, "select 1; select from;")
	if !IsLoaded() || len(statements) != 2 {
		t.Fatalf("loaded = %t, got %d statements", IsLoaded(), len(statements))
	}
	if first := statements[0]; first.Error != nil || first.Kind == nil || *first.Kind != "SelectStmt" {
		t.Errorf("expected a SELECT, got %+v", first)
	}
	if second := statements[1]; second.Error == nil || second.Kind != nil {
		t.Errorf("expected a parse error, got %+v", second)
	}
}

func TestParseStatementsForDisabledScan(t *testing.T) {
	defer func() {
		failure, ok := recover().(error)
		if !ok || !strings.Contains(failure.Error(), "pg-parser is not loaded") {
			t.Errorf("expected an unavailable parser, got %v", failure)
		}
	}()
	ParseStatementsFor(false, "select 1")
}

func TestDollarTagLengthLimit(t *testing.T) {
	// DOLLAR_TAG is matched against the first 80 UTF-16 units, so a tag of 81 units never matches.
	within := "$" + strings.Repeat("a", 78) + "$"
	beyond := "$" + strings.Repeat("a", 79) + "$"
	if got := dollarTag(within+"x;y"+within, 0); got != within {
		t.Errorf("80-unit tag: got %q", got)
	}
	if got := dollarTag(beyond+"x;y"+beyond, 0); got != "" {
		t.Errorf("81-unit tag matched: %q", got)
	}
}

func TestSplitStatementRangesReadsDelimiterCommands(t *testing.T) {
	text := "Delimiter $$\nselect 1; select 2$$\nDELIMITER\t;\nselect 3; delimiters"
	var statements []string
	for _, statement := range splitStatementRanges(text) {
		statements = append(statements, text[statement.Start:statement.End])
	}
	if want := []string{"select 1; select 2", "select 3", "delimiters"}; !reflect.DeepEqual(statements, want) {
		t.Errorf("got %q, want %q", statements, want)
	}
	// One long line used to be read to its end for every statement, which took minutes at this size.
	if count := len(splitStatementRanges(strings.Repeat("a;", 500_000))); count != 500_000 {
		t.Errorf("got %d statements", count)
	}
}

func TestSqliteBracketsKeepOffsetsAndNestedOpeners(t *testing.T) {
	source := "SELECT '[x]', [a[b], [`FROM`;"
	rebuilt, identifiers, lastOpener := "", []string{}, -1
	for _, token := range sqliteTokens(source) {
		rebuilt += token.text
		if token.identifier != "" {
			identifiers = append(identifiers, fmt.Sprintf("%s@%d", token.text, token.offset))
		}
		if token.punctuation == "[" {
			lastOpener = token.offset
		}
	}
	want := []string{fmt.Sprintf("[a[b]@%d", strings.Index(source, "[a")), fmt.Sprintf("`FROM`@%d", strings.Index(source, "`"))}
	if rebuilt != source || !slices.Equal(identifiers, want) || lastOpener != strings.LastIndex(source, "[") {
		t.Errorf("text %q, identifiers %q, last opener %d", rebuilt, identifiers, lastOpener)
	}
}
