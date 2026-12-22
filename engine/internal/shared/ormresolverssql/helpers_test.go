package ormresolverssql

import "testing"

func TestMainStatement(test *testing.T) {
	cases := []struct {
		code            string
		keepParentheses bool
		want            string
		wantOk          bool
	}{
		{"  DELETE FROM t WHERE id IN (select 1)  ", false, "DELETE FROM t WHERE id IN", true},
		{"WITH recent AS (SELECT 1) DELETE FROM t", false, "DELETE FROM t", true},
		{"WITH recent AS (SELECT 1) DELETE FROM t WHERE x IN (1)", true, "DELETE FROM t WHERE x IN (1)", true},
		{"select (1", false, "", false},
		{"select 1)", false, "", false},
		{"select (\U0001F600) from t", true, "select (\U0001F600) from t", true},
	}
	for _, testCase := range cases {
		got, ok := MainStatement(testCase.code, testCase.keepParentheses)
		if got != testCase.want || ok != testCase.wantOk {
			test.Errorf("MainStatement(%q, %v) = %q, %v; want %q, %v", testCase.code, testCase.keepParentheses, got, ok, testCase.want, testCase.wantOk)
		}
	}
}

func TestStripParenthesizedSql(test *testing.T) {
	cases := map[string]string{
		"a (b (c) d) e":   "a () e",
		"a ) b":           "a ) b",
		"select (x), (y)": "select (), ()",
	}
	for input, want := range cases {
		if got := stripParenthesizedSql(input); got != want {
			test.Errorf("stripParenthesizedSql(%q) = %q; want %q", input, got, want)
		}
	}
}

func TestIsPlainColumnText(test *testing.T) {
	cases := map[string]bool{
		"id":                 true,
		" users.id ":         true,
		"users.*":            true,
		"*.id":               false,
		"id as user_id":      true,
		"id as \"weird id\"": false,
		"count(id)":          false,
		"\"id\"":             true,
		"`id`":               true,
		"\"":                 false,
	}
	for input, want := range cases {
		if got := isPlainColumnText(input); got != want {
			test.Errorf("isPlainColumnText(%q) = %v; want %v", input, got, want)
		}
	}
}

// Expected values come from the TypeScript implementation (dist build of row-sources.ts and sql-statement-text.ts).
func TestSqlTextMatchesTypeScript(test *testing.T) {
	cases := []struct {
		sql, mask, outer, withBackticks, withIdentifiers, main, mainKeepingParentheses string
		mainOk                                                                         bool
	}{
		{"SELECT `a`, [b c], \"d\" FROM t WHERE x = 'it''s' /* c */ -- tail\n AND y IN (select 1)", "SELECT \"\", \"\", \"d\" FROM t WHERE x = ''    \n AND y IN (select 1)", "SELECT \"\", \"\", \"d\" FROM t WHERE x = ''    \n AND y IN ()", "SELECT \"a\", [b c], \"\" FROM t WHERE x = ''    \n AND y IN (select 1)", "SELECT `a`, [b c], \"d\" FROM t WHERE x = ''    \n AND y IN (select 1)", "SELECT `a`, [b c], \"d\" FROM t WHERE x = ''    \n AND y IN", "SELECT `a`, [b c], \"d\" FROM t WHERE x = ''    \n AND y IN (select 1)", true},
		{"select [unclosed `x` from t", "select [unclosed \"\" from t", "select [unclosed \"\" from t", "select [unclosed \"x\" from t", "select [unclosed `x` from t", "select [unclosed `x` from t", "select [unclosed `x` from t", true},
		{"WITH recent AS (SELECT 1), archived AS MATERIALIZED (SELECT 2) DELETE FROM t WHERE id IN (select id from u)", "WITH recent AS (SELECT 1), archived AS MATERIALIZED (SELECT 2) DELETE FROM t WHERE id IN (select id from u)", "WITH recent AS (), archived AS MATERIALIZED () DELETE FROM t WHERE id IN ()", "WITH recent AS (SELECT 1), archived AS MATERIALIZED (SELECT 2) DELETE FROM t WHERE id IN (select id from u)", "WITH recent AS (SELECT 1), archived AS MATERIALIZED (SELECT 2) DELETE FROM t WHERE id IN (select id from u)", "DELETE FROM t WHERE id IN", "DELETE FROM t WHERE id IN (select id from u)", true},
		{"select \"order\", \"my_col\", `my_col2` from \"T\"", "select \"\", \"my_col\", \"\" from \"T\"", "select \"\", \"my_col\", \"\" from \"T\"", "select \"\", \"\", \"my_col2\" from \"\"", "select \"\", \"my_col\", `my_col2` from \"T\"", "select \"\", \"my_col\", `my_col2` from \"T\"", "select \"\", \"my_col\", `my_col2` from \"T\"", true},
		{"update t set a = $$x$$ where b = $tag$y$tag$ ;", "update t set a = '' where b = '' ;", "update t set a = '' where b = '' ;", "update t set a = '' where b = '' ;", "update t set a = '' where b = '' ;", "update t set a = '' where b = '' ;", "update t set a = '' where b = '' ;", true},
		{"select 😀 (😀 x) from (a)", "select 😀 (😀 x) from (a)", "select 😀 () from ()", "select 😀 (😀 x) from (a)", "select 😀 (😀 x) from (a)", "select 😀        from", "select 😀 (😀 x) from (a)", true},
		{"SELECT * FROM t WHERE a=1 ) (", "SELECT * FROM t WHERE a=1 ) (", "SELECT * FROM t WHERE a=1 ) (", "SELECT * FROM t WHERE a=1 ) (", "SELECT * FROM t WHERE a=1 ) (", "", "", false},
	}
	for _, testCase := range cases {
		if got := MaskSqlLiteralsAndComments(testCase.sql); got != testCase.mask {
			test.Errorf("MaskSqlLiteralsAndComments(%q) = %q; want %q", testCase.sql, got, testCase.mask)
		}
		if got := MaskOuterSql(testCase.sql); got != testCase.outer {
			test.Errorf("MaskOuterSql(%q) = %q; want %q", testCase.sql, got, testCase.outer)
		}
		if got := SqlCodeWithIdentifiers(testCase.sql, true); got != testCase.withBackticks {
			test.Errorf("SqlCodeWithIdentifiers(%q, true) = %q; want %q", testCase.sql, got, testCase.withBackticks)
		}
		code := SqlCodeWithIdentifiers(testCase.sql, false)
		if code != testCase.withIdentifiers {
			test.Errorf("SqlCodeWithIdentifiers(%q, false) = %q; want %q", testCase.sql, code, testCase.withIdentifiers)
		}
		main, ok := MainStatement(code, false)
		mainKept, _ := MainStatement(code, true)
		if main != testCase.main || ok != testCase.mainOk || mainKept != testCase.mainKeepingParentheses {
			test.Errorf("MainStatement(%q) = %q, %v, kept %q; want %q, %v, kept %q", code, main, ok, mainKept, testCase.main, testCase.mainOk, testCase.mainKeepingParentheses)
		}
	}
}

func TestMaskSqlLiteralsKeepsSqlAfterAnUnmatchedBracket(test *testing.T) {
	if got := MaskSqlLiteralsAndComments("[a[b] [`FROM`"); got != `"" [""` {
		test.Errorf("MaskSqlLiteralsAndComments = %q", got)
	}
}
