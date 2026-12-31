package requestsql

import (
	"reflect"
	"testing"
)

// The expected values were recorded from the TypeScript implementation run in Node.

func TestStripSqlCommentsAndLiterals(t *testing.T) {
	cases := []struct {
		name                                            string
		sql                                             string
		mysql, preserveIdentifiers, backtickIdentifiers bool
		want                                            string
	}{
		{"comments and literals", "SELECT 'a,b' /* c */ FROM t -- x\n WHERE a = \"q\"", false, false, false, "SELECT ''   FROM t  \n WHERE a = \"\""},
		{"mysql backticks preserved", "select `a`, \"b\" from `t` # c\nx", true, true, true, "select \"a\", \"\" from \"t\"  \nx"},
		{"keyword identifier is not preserved", "select \"id\", \"from\" from \"t\"", false, true, false, "select \"id\", \"\" from \"t\""},
		{"escape string and dollar quotes", "x = E'it\\'s' || $tag$body$tag$ || $$q$$", false, false, false, "x = E'' || '' || ''"},
		{"nested block comment and unterminated literal", "a /* b /* nested */ c */ d 'unterminated", false, false, false, "a   d ''"},
		{"non-ascii text", "naïve 'é' \"é\" -- é\nzé", false, true, false, "naïve '' \"\"  \nzé"},
		{"unterminated literal with a non-ascii tail", "select 'ab\u00e9", false, true, false, "select ''"},
		{"mysql dash comments", "--x\n- -y\n--\tz", true, false, true, "--x\n- -y\n "},
	}
	for _, testCase := range cases {
		got := StripSqlCommentsAndLiterals(testCase.sql, testCase.mysql, testCase.preserveIdentifiers, testCase.backtickIdentifiers)
		if got != testCase.want {
			t.Errorf("%s: got %q, want %q", testCase.name, got, testCase.want)
		}
	}
}

func TestTopLevelSelectStar(t *testing.T) {
	found := func(fromClause string) *SelectStar { return &SelectStar{IsSelectStar: true, FromClause: fromClause} }
	cases := []struct {
		sql  string
		want *SelectStar
	}{
		{"SELECT * FROM users", found("users")},
		{"select u.* , id from users u", found("users u")},
		{"with a as (select 1), b as materialized (select 2) select * from a", found("a")},
		{"WITH RECURSIVE r AS (select 1) SELECT t.* FROM r", found("r")},
		{"select top 10 * from t", found("t")},
		{"select distinct on (a) * from t", found("t")},
		{"select count(*) from t", nil},
		{"select * from (select 1) s", nil},
		{"select * from information_schema.tables", nil},
		{"select id from t", nil},
		{"select [t].* from [t]", found("[t]")},
		{"select\u00a0* from x", found("x")},
		{"select * from\u00a0x", found("x")},
		{"select a,* from t", found("t")},
		{"SELECT *FROM users", found("users")},
		{"select u.*FROM users u", found("users u")},
		{"select count(*)from t", nil},
		{"select price*from_rate from t", nil},
		{"with x as (select 1)", nil},
		{"select \"t\".* from `t`", found("\"\"")},
	}
	for _, testCase := range cases {
		if got := TopLevelSelectStar(testCase.sql); !reflect.DeepEqual(got, testCase.want) {
			t.Errorf("%q: got %+v, want %+v", testCase.sql, got, testCase.want)
		}
	}
}

func TestTopLevelInsertValues(t *testing.T) {
	cases := []struct {
		sql  string
		want *InsertValues
	}{
		{"insert into t (a, b) values (1, 2)", &InsertValues{Columns: []string{"a", "b"}, Values: []string{"1", "2"}}},
		{"INSERT INTO \"T\" (\"A\",b) VALUES ('x,y', f(1,2))", &InsertValues{Columns: []string{"a", "b"}, Values: []string{"''", "f(1,2)"}}},
		{"insert into t (a) values (1), (2)", nil},
		{"insert into t (a,b) values (1)", nil},
		{"insert into t(a)values(1) -- c", nil},
	}
	for _, testCase := range cases {
		if got := TopLevelInsertValues(testCase.sql); !reflect.DeepEqual(got, testCase.want) {
			t.Errorf("%q: got %+v, want %+v", testCase.sql, got, testCase.want)
		}
	}
}
