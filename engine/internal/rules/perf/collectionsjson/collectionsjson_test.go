package collectionsjson

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func TestOptionalTotalCondition(t *testing.T) {
	for _, name := range []string{"country", "account", "discount", "firstName", "subtotal", "redistribute", "accountId", "discountCode", "counter", "countryCode", "totally"} {
		if optionalTotalCondition.Test("req.query." + name) {
			t.Errorf("unrelated guard %q", name)
		}
	}
	for _, name := range []string{"includeCount", "withTotal", "firstPage", "isFirstPage", "cachedTotal", "include_count", "redis", "page === 1",
		"needsTotal", "wantTotal", "returnTotal", "shouldCount", "isCached", "useCache", "withTotals", "totalNeeded",
		"INCLUDE_TOTAL", "currentPage === 1", "pageOffset === 0"} {
		if !optionalTotalCondition.Test("req.query." + name) {
			t.Errorf("missed guard %q", name)
		}
	}
}

func TestSqlCountOnly(t *testing.T) {
	cases := []struct {
		text  string
		alias string
		ok    bool
	}{
		{"SELECT COUNT(*) AS total FROM users", "total", true},
		{"select count(*) from users", "", true},
		{"select count(distinct (a)) n from users", "n", true},
		{"SELECT COUNT(`id`) AS `n` FROM x", "n", true},
		{"select count(')') from users", "", true},
		{"select count(id # ) ignored\n) as total from users", "total", true},
		{"select count(id--1) as total from users", "total", true},
		{"select count(* from users", "", false},
		{"select name from users", "", false},
		{"select count(*) + 1 from users", "", false},
	}
	for _, testCase := range cases {
		alias, ok := sqlCountOnly(testCase.text)
		if alias != testCase.alias || ok != testCase.ok {
			t.Errorf("sqlCountOnly(%q) = (%q, %v), want (%q, %v)", testCase.text, alias, ok, testCase.alias, testCase.ok)
		}
	}
}

func TestSqlFromTable(t *testing.T) {
	cases := map[string]string{
		"select * from users where id = 1":     "users",
		"select (select 1 from a) from b":      "b",
		"select 'from x' from y":               "y",
		"select * from `db`.`t`":               "`db`.`t`",
		"select * -- from hidden\nfrom shown":  "shown",
		"select * # from hidden\nfrom shown":   "shown",
		"select id--1 from users":              "users",
		"select '#' from users":                "users",
		"select * --\tfrom fake\nfrom users":   "users",
		"select /* from hidden */ * from real": "real",
		"select 1":                             "",
		"select afrom from t":                  "t",
	}
	for text, want := range cases {
		if got := sqlFromTable(text); got != want {
			t.Errorf("sqlFromTable(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestSqlFromTableSkipsNonAsciiText(t *testing.T) {
	if got := sqlFromTable("select 'é\\'' from naïve"); got != "na" {
		t.Errorf("sqlFromTable = %q, want na (\\w is ASCII only)", got)
	}
}

func TestPrismaColumns(t *testing.T) {
	cases := []struct {
		column model.SchemaColumn
		wide   bool
		small  bool
	}{
		{model.SchemaColumn{Name: "body", Type: "Json"}, true, false},
		{model.SchemaColumn{Name: "Metadata", Type: "Json"}, true, true},
		{model.SchemaColumn{Name: "tags", Type: "Json[]"}, true, true},
		{model.SchemaColumn{Name: "blob", Type: "Bytes"}, true, false},
		{model.SchemaColumn{Name: "text", Type: "String", NativeType: "Text"}, true, false},
		{model.SchemaColumn{Name: "name", Type: "String"}, false, false},
	}
	for _, testCase := range cases {
		if got := IsWidePrismaColumn(&testCase.column); got != testCase.wide {
			t.Errorf("IsWidePrismaColumn(%s) = %v", testCase.column.Name, got)
		}
		if got := LooksLikeSmallJson(&testCase.column); got != testCase.small {
			t.Errorf("LooksLikeSmallJson(%s) = %v", testCase.column.Name, got)
		}
	}
}

func TestColumnLabel(t *testing.T) {
	if got := ColumnLabel(&model.SchemaColumn{Name: "body", Type: "String", NativeType: "Text"}); got != "body (Text)" {
		t.Errorf("ColumnLabel = %q", got)
	}
	if got := ColumnLabel(&model.SchemaColumn{Name: "body", Type: "Json"}); got != "body (Json)" {
		t.Errorf("ColumnLabel = %q", got)
	}
}

func TestPagePackages(t *testing.T) {
	packages := PagePackages{Libraries: []string{"knex"}}
	if !packages.isSet() || !packages.includes("knex") || packages.includes("kysely") {
		t.Error("array form")
	}
	if named := (PagePackages{Named: "prisma"}); !named.isSet() || named.includes("prisma") {
		t.Error("named form")
	}
	if (PagePackages{}).isSet() {
		t.Error("zero value is undefined")
	}
}
