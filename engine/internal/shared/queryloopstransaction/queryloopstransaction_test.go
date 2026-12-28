package queryloopstransaction

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
)

// The expectations below are the results of transaction-flow.js and Node's path.posix on the same inputs.

func TestIsWriteSqlMatchesTypeScript(testing *testing.T) {
	cases := []struct {
		sql    string
		mysql  bool
		write  bool
		masked string
	}{
		{"select 1", false, false, "select 1"},
		{"INSERT INTO t VALUES (1)", false, true, "INSERT INTO t VALUES (1)"},
		{"  update t set a=1", false, true, "  update t set a=1"},
		{"select 1; delete from t", false, true, "select 1; delete from t"},
		{"with a as (select 1) select * from a", false, false, "with a as (select 1) select * from a"},
		{"with a as (delete from t returning *) select * from a", false, true, "with a as (delete from t returning *) select * from a"},
		{"with recursive a(x) as materialized (select 1) update t set x = 1", false, true, "with recursive a(x) as materialized (select 1) update t set x = 1"},
		{"with a as not materialized (select 1), b as (select 2) insert into t select 1", false, true, "with a as not materialized (select 1), b as (select 2) insert into t select 1"},
		{"select 1 -- insert\n", false, false, "select 1  \n"},
		{"select /* delete */ 1", false, false, "select   1"},
		{"select 'insert into x'", false, false, "select ''"},
		{"# comment\ninsert into t values (1)", true, true, " \ninsert into t values (1)"},
		{"# comment\ninsert into t values (1)", false, true, " \ninsert into t values (1)"},
		{"select 1 # x\n; update t set a = 1", true, true, "select 1  \n; update t set a = 1"},
		{"select 1 # x\n; update t set a = 1", false, true, "select 1  \n; update t set a = 1"},
		{"(select 1); (delete from t)", false, true, "(select 1); (delete from t)"},
		{"((((select 1))))", false, false, "((((select 1))))"},
		{"with a as (select 1", false, false, "with a as (select 1"},
		{"with a (x, y as (select 1) delete from t", false, false, "with a (x, y as (select 1) delete from t"},
		{"replace into t values (1)", true, true, "replace into t values (1)"},
		{"select `insert` from t", true, false, "select `` from t"},
		{"select \"update\" from t", false, false, "select \"\" from t"},
		{"select\u00a0 1;\u00a0delete from t", false, true, "select\u00a0 1;\u00a0delete from t"},
		{"select 1;\u2028delete from t", false, true, "select 1;\u2028delete from t"},
		{"merge into t using s on 1=1", false, true, "merge into t using s on 1=1"},
		{"with a as (select 1) (delete from t)", false, true, "with a as (select 1) (delete from t)"},
		{"--\ninsert into t values (1)", true, true, " \ninsert into t values (1)"},
		{"-- x\ninsert into t values (1)", false, true, " \ninsert into t values (1)"},
		{"with x as (select 1), y as (select 2) select 1", false, false, "with x as (select 1), y as (select 2) select 1"},
		{"with", false, false, "with"},
		{"", false, false, ""},
		{";;;", false, false, ";;;"},
		{"select 😀 1; insert into t values (1)", false, true, "select 😀 1; insert into t values (1)"},
		{"((((((((((((((((((((((((((((((((((((((((((((((((((((((((((((((((((((((delete from t))))))))))))))))))))))))))))))))))))))))))))))))))))))))))))))))))))))", false, false, ""},
		{"((((((((((((((((((((((((((((((((((((((((((((((((((((((((((((delete from t))))))))))))))))))))))))))))))))))))))))))))))))))))))))))))", false, true, ""},
	}
	for _, testCase := range cases {
		if got := IsWriteSql(testCase.sql, testCase.mysql); got != testCase.write {
			testing.Errorf("IsWriteSql(%q, %v) = %v, want %v", testCase.sql, testCase.mysql, got, testCase.write)
		}
		if testCase.masked != "" {
			if got := maskSql(testCase.sql, true); got != testCase.masked {
				testing.Errorf("maskSql(%q, true) = %q, want %q", testCase.sql, got, testCase.masked)
			}
		}
	}
}

func TestPosixPathMatchesNode(testing *testing.T) {
	cases := []struct{ from, spec, base, target, ext, fromWithSlashExt, hiddenExt, doubleDotExt string }{
		{"/a/b/c.ts", "./x.js", "/a/b", "/a/b/x.js", ".js", ".ts", "", "."},
		{"C:/a/b/c.ts", "../../../x", "C:/a/b", "x", "", ".ts", "", "."},
		{"/a/b/c.ts", "./foo/", "/a/b", "/a/b/foo/", "", ".ts", "", "."},
		{"/a/b/c.ts", "../x/./y.mjs", "/a/b", "/a/x/y.mjs", ".mjs", ".ts", "", "."},
		{"/a/b", "./", "/a", "/a/", "", "", "", "."},
		{"/a", "../..", "/", "/", "", "", "", "."},
		{"a/b.ts", "../../c", "a", "../c", "", ".ts", "", "."},
	}
	for _, testCase := range cases {
		base := nodepath.Posix.Dirname(testCase.from)
		if base != testCase.base {
			testing.Errorf("nodepath.Posix.Dirname(%q) = %q, want %q", testCase.from, base, testCase.base)
		}
		target := nodepath.Posix.Normalize(nodepath.Posix.Join(base, testCase.spec))
		if target != testCase.target {
			testing.Errorf("join/normalize(%q, %q) = %q, want %q", base, testCase.spec, target, testCase.target)
		}
		if got := nodepath.Posix.Extname(target); got != testCase.ext {
			testing.Errorf("nodepath.Posix.Extname(%q) = %q, want %q", target, got, testCase.ext)
		}
		if got := nodepath.Posix.Extname(testCase.from + "/"); got != testCase.fromWithSlashExt {
			testing.Errorf("nodepath.Posix.Extname(%q) = %q, want %q", testCase.from+"/", got, testCase.fromWithSlashExt)
		}
		if got := nodepath.Posix.Extname("/a/.b"); got != testCase.hiddenExt {
			testing.Errorf("nodepath.Posix.Extname(/a/.b) = %q, want %q", got, testCase.hiddenExt)
		}
		if got := nodepath.Posix.Extname("/a/b.."); got != testCase.doubleDotExt {
			testing.Errorf("nodepath.Posix.Extname(/a/b..) = %q, want %q", got, testCase.doubleDotExt)
		}
	}
}
