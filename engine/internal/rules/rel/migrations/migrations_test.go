package migrations

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func annotatedUnit(t *testing.T, dialect string, inTransaction bool, operations string) *unit {
	t.Helper()
	decoded, err := decodeOperations(json.RawMessage(operations))
	if err != nil {
		t.Fatal(err)
	}
	annotateUnit(decoded, inTransaction, dialect)
	return &unit{framework: "sql", dialect: dialect, operations: decoded}
}

func ruleIDs(findings []*rule.Finding) []string {
	ids := make([]string, 0, len(findings))
	for _, finding := range findings {
		ids = append(ids, finding.RuleID())
	}
	return ids
}

func TestCompactSQLDropsCommentsAndTruncatesByUTF16Length(t *testing.T) {
	if got := compactSQL(someText("CREATE  INDEX -- note\n  i ON t (c);")); got != "CREATE INDEX i ON t (c)" {
		t.Fatalf("compactSQL = %q", got)
	}
	long := strings.Repeat("😀", 100)
	got := compactSQL(someText(long))
	if !strings.HasSuffix(got, "...") || strings.Count(got, "😀") != 78 {
		t.Fatalf("compactSQL kept %d surrogate pairs of %q", strings.Count(got, "😀"), got)
	}
	if compactSQL(nullValue) != "" {
		t.Fatal("compactSQL of null is not empty")
	}
}

func TestDefaultExpressionReadsCallsNullAndPlaceholders(t *testing.T) {
	var expression defaultExpression
	tree := `{"FuncCall":{"funcname":[{"String":{"sval":"pg_catalog"}},{"String":{"sval":"NOW"}}],` +
		`"args":[{"FuncCall":{"funcname":[{"String":{"sval":"random"}}]}}]}}`
	if err := json.Unmarshal([]byte(tree), &expression); err != nil {
		t.Fatal(err)
	}
	want := []functionCall{{name: "now", hasArguments: true}, {name: "random"}}
	if !slices.Equal(expression.calls, want) || expression.nullConstant || expression.dynamic {
		t.Fatalf("defaultExpression = %+v", expression)
	}
	if err := json.Unmarshal([]byte(`{"A_Const":{"isnull":true}}`), &expression); err != nil || !expression.nullConstant {
		t.Fatalf("NULL constant not recognised: %+v %v", expression, err)
	}
	if err := json.Unmarshal([]byte(`{"ColumnRef":{"fields":[{"String":{"sval":"__bpc_dynamic_0"}}]}}`), &expression); err != nil || !expression.dynamic {
		t.Fatalf("placeholder not recognised: %+v %v", expression, err)
	}
}

func TestPostgresIndexOnExistingTableNeedsConcurrently(t *testing.T) {
	index := `{"kind":"create-index","table":"orders","index":"orders_note_idx","sql":"CREATE INDEX orders_note_idx ON orders (note)","file":"m.sql","line":3,"column":1}`
	findings := checkPostgresUnit(annotatedUnit(t, "postgres", true, "["+index+"]"), newPostgresRegistry())
	if !slices.Contains(ruleIDs(findings), "migration-index-not-concurrent") {
		t.Fatalf("existing table: got %v", ruleIDs(findings))
	}
	created := `{"kind":"create-table","table":"orders","sql":"CREATE TABLE orders (note text)","file":"m.sql","line":1,"column":1}`
	findings = checkPostgresUnit(annotatedUnit(t, "postgres", true, "["+created+","+index+"]"), newPostgresRegistry())
	if slices.Contains(ruleIDs(findings), "migration-index-not-concurrent") {
		t.Fatalf("table created in the same unit: got %v", ruleIDs(findings))
	}
}

func TestDecodePostgresRegistryKeepsUnnamedChecksApart(t *testing.T) {
	registry, err := decodePostgresRegistry(json.RawMessage(`{"columnTypes":{"$map":[]},"indexTables":{"$map":[]},` +
		`"notNullChecks":{"$map":[["[null,\"orders\"]",{"$map":[[null,{"column":"a","validated":true}],[null,{"column":"b","validated":false}],["named",{"column":"c","validated":true}]]}]]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if checks := registry.notNullChecks[`[null,"orders"]`]; len(checks) != 3 {
		t.Fatalf("decoded %d checks, want 3: %+v", len(checks), checks)
	}
}

func TestSqliteUnparsedStatementReportsTheSqliteDialect(t *testing.T) {
	unparsed := `{"kind":"unparsed","sql":"CREATE TABLE (","file":"m.sql","line":2,"column":1,"parseError":{"message":"syntax error","line":2}}`
	findings := checkSqliteUnit(annotatedUnit(t, "sqlite", false, "["+unparsed+"]"))
	if len(findings) != 1 || findings[0].RuleID() != "migration-unparsed" || findings[0].String("dialect") != "sqlite" {
		t.Fatalf("got %v", ruleIDs(findings))
	}
}

// ASCII text has no offset table; both kinds must answer alike, clamped at the ends as the TypeScript clamps.
func TestSourceTextOffsets(t *testing.T) {
	for text, expected := range map[string][][3]int{
		// {byte offset, its parser offset, the byte offset of that UTF-16 offset}
		"ab\ncd":             {{-1, 0, 0}, {0, 0, 0}, {3, 3, 3}, {5, 5, 5}, {9, 5, 5}},
		"a\u00e9\U0001F600b": {{-1, 0, 0}, {1, 1, 1}, {2, 2, 3}, {3, 2, 3}, {5, 4, 7}, {7, 4, 7}, {8, 5, 8}, {9, 5, 8}},
	} {
		source := newSourceText(text)
		for _, offsets := range expected {
			units := source.parserOffset(offsets[0])
			if units != offsets[1] || source.byteOffset(units) != offsets[2] {
				t.Errorf("%q at %d: UTF-16 offset %d and back %d, want %v", text, offsets[0], units, source.byteOffset(units), offsets[1:])
			}
		}
	}
}

func TestPossibleTableAliasReadsQuotedNames(t *testing.T) {
	unqualified := func(name string) string { return tableKey(someText(name), "postgres", text{}).value }
	qualified := func(schema string, name string) string {
		return tableKey(someText(name), "postgres", someText(schema)).value
	}
	users := tableIdentity{Table: someText("users"), TableSchema: someText("public")}
	for key, want := range map[string]bool{
		unqualified("users"):         true,
		qualified("public", "users"): false,
		unqualified(`x","users`):     false,
		unqualified("all_users"):     false,
		qualified("[null,", "users"): false,
		unqualified(`x,"users"]`):    false,
	} {
		if got := isPossibleTableAlias(users, key); got != want {
			t.Errorf("%s: %v, want %v", key, got, want)
		}
	}
	bare := tableIdentity{Table: someText(`we"ird`)}
	if !isPossibleTableAlias(bare, qualified("public", `we"ird`)) || isPossibleTableAlias(bare, unqualified(`we"ird`)) {
		t.Error("a bare name may be the qualified table only")
	}
}
