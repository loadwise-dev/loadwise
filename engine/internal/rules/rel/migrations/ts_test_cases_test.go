package migrations

import (
	"encoding/json"
	"os"
	"path"
	"reflect"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/pgquery"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type discoveredFile struct {
	Path      string `json:"path"`
	Framework string `json:"framework"`
	Dialect   string `json:"dialect"`
}

type wantedDiscovery struct {
	Files   []discoveredFile `json:"files"`
	Skipped []string         `json:"skipped"`
	Notes   []string         `json:"notes"`
}

// testdata/ts_test_cases.json holds the calls the TypeScript migration tests made, with what TypeScript returned.
type typescriptTestCases struct {
	Discover []struct {
		Files   map[string]string `json:"files"`
		Dialect string            `json:"dialect"`
		Root    string            `json:"root"`
		Error   string            `json:"error"`
		Want    *wantedDiscovery  `json:"want"`
	} `json:"discover"`
	SQL []struct {
		Dialect        string            `json:"dialect"`
		File           string            `json:"file"`
		Text           string            `json:"text"`
		StatementCount int               `json:"statementCount"`
		Operations     []json.RawMessage `json:"operations"`
	} `json:"sql"`
	Code        []codeExtractionCase `json:"code"`
	Transaction []struct {
		Framework  string `json:"framework"`
		Statements int    `json:"statements"`
		Want       bool   `json:"want"`
	} `json:"transaction"`
	Hash []struct {
		Text string `json:"text"`
		Want string `json:"want"`
	} `json:"hash"`
	Review []struct {
		Findings []struct {
			Line   int    `json:"line"`
			RuleID string `json:"ruleId"`
			Had    string `json:"had"`
			Want   string `json:"want"`
		} `json:"findings"`
		Text    string `json:"text"`
		SQLFile bool   `json:"sqlFile"`
	} `json:"review"`
}

func loadTypescriptTestCases(t *testing.T) typescriptTestCases {
	t.Helper()
	content, err := os.ReadFile("testdata/ts_test_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases typescriptTestCases
	if err := json.Unmarshal(content, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

func TestDiscoverEqualsTypescriptTests(t *testing.T) {
	for index, test := range loadTypescriptTestCases(t).Discover {
		root := path.Join("/project", test.Root)
		files := map[string]string{}
		for name, text := range test.Files {
			files["/project/"+name] = text
		}
		discovery, err := Discover(vfstest.FromMap(files, false), root, test.Dialect)
		if test.Error != "" {
			if err == nil || err.Error() != test.Error {
				t.Errorf("case %d: error %v, want %q", index, err, test.Error)
			}
			continue
		}
		if err != nil {
			t.Errorf("case %d: %v", index, err)
			continue
		}
		got := wantedDiscovery{Files: []discoveredFile{}, Skipped: discovery.Skipped, Notes: discovery.Notes}
		for _, file := range discovery.Files {
			got.Files = append(got.Files, discoveredFile{file.Path[len(root)+1:], file.Framework, file.Dialect})
		}
		if !slices.Equal(got.Files, test.Want.Files) || !slices.Equal(got.Skipped, test.Want.Skipped) || !slices.Equal(got.Notes, test.Want.Notes) {
			t.Errorf("case %d %v:\n got %+v\nwant %+v", index, test.Files, got, *test.Want)
		}
	}
}

func TestExtractionEqualsTypescriptTests(t *testing.T) {
	if err := pgquery.Load(); err != nil {
		t.Skip("libpg-query.wasm is not embedded: run node scripts/go-engine/build.mjs first")
	}
	cases := loadTypescriptTestCases(t)
	for _, expected := range cases.SQL {
		extraction, err := extractSQLText(expected.Text, expected.Dialect, expected.File)
		if err != nil {
			t.Errorf("%q: %v", expected.Text, err)
			continue
		}
		if extraction.statementCount != expected.StatementCount {
			t.Errorf("%q: %d statements, want %d", expected.Text, extraction.statementCount, expected.StatementCount)
		}
		compareOperations(t, expected.Text, extraction.operations, expected.Operations)
	}
	for _, expected := range cases.Code {
		extraction, err := extractCodeFile(expected.Text, expected.File, expected.Dialect)
		if err != nil {
			t.Errorf("%q: %v", expected.Text, err)
			continue
		}
		if extraction.framework != expected.Framework || extraction.helpersTruncated != expected.HelpersTruncated || len(extraction.units) != len(expected.Units) {
			t.Errorf("%q: framework %q, truncated %v, %d units", expected.Text, extraction.framework, extraction.helpersTruncated, len(extraction.units))
			continue
		}
		for index, unit := range expected.Units {
			if extraction.units[index].inTransaction != unit.InTransaction {
				t.Errorf("%q: unit %d inTransaction %v", expected.Text, index, extraction.units[index].inTransaction)
			}
			compareOperations(t, expected.Text, extraction.units[index].operations, unit.Operations)
		}
	}
}

func compareOperations(t *testing.T, text string, got []*migrationOperation, want []json.RawMessage) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%q: %d operations, want %d", text, len(got), len(want))
		return
	}
	for index, raw := range want {
		var expected migrationOperation
		if err := json.Unmarshal(raw, &expected); err != nil {
			t.Fatal(err)
		}
		operation := *got[index]
		operation.position = 0
		if !reflect.DeepEqual(operation, expected) {
			t.Errorf("%q: operation %d\n got %s\nwant %s", text, index, describe(operation), describe(expected))
		}
	}
}

func TestMappedOffsetsMovePositions(t *testing.T) {
	if err := pgquery.Load(); err != nil {
		t.Skip("libpg-query.wasm is not embedded: run node scripts/go-engine/build.mjs first")
	}
	mapped := func(offset int) sourcePosition { return sourcePosition{line: 100, column: float64(offset)} }
	extraction, err := extractMappedSQLText("\n  CREATE INDEX i ON t (a);", "postgres", "x.ts", mapped)
	if err != nil {
		t.Fatal(err)
	}
	if got := extraction.operations[0]; got.Line != 100 || got.Column != 3 {
		t.Errorf("position %v:%v, want 100:3", got.Line, got.Column)
	}
}

func TestEnforcementHelpersEqualTypescriptTests(t *testing.T) {
	cases := loadTypescriptTestCases(t)
	for _, test := range cases.Transaction {
		if got := sqlFileInTransaction(test.Framework, test.Statements); got != test.Want {
			t.Errorf("%s with %d statements: in transaction %v", test.Framework, test.Statements, got)
		}
	}
	for _, test := range cases.Hash {
		if got := HashMigration(test.Text); got != test.Want {
			t.Errorf("%q: hash %s, want %s", test.Text, got, test.Want)
		}
	}
	for _, test := range cases.Review {
		for _, wanted := range test.Findings {
			finding := rule.NewObject().Set("line", wanted.Line).Set("ruleId", wanted.RuleID)
			reason, _ := reviewedReason(splitLines(test.Text), &rule.Finding{Object: *finding}, test.SQLFile)
			if wanted.Had != "" {
				reason = wanted.Had
			}
			if reason != wanted.Want {
				t.Errorf("%q line %d %s: reason %q, want %q", test.Text, wanted.Line, wanted.RuleID, reason, wanted.Want)
			}
		}
	}
}

func TestAnnotateUnitTracksNewTablesAndExplicitTransactions(t *testing.T) {
	step := func(kind string, table string) *migrationOperation {
		operation := createOperation(kind, "m.sql")
		operation.Table = someText(table)
		return operation
	}
	renamed := step("rename-table", "fresh")
	renamed.NewName = someText("renamed")
	explicit := step("create-index", "t")
	explicit.ExplicitTransaction = true
	for _, test := range []struct {
		name          string
		dialect       string
		operations    []*migrationOperation
		createdInUnit []bool
		inTransaction []bool
	}{
		{"created and renamed", "postgres",
			[]*migrationOperation{step("create-index", "old"), step("create-table", "fresh"), step("create-index", "fresh"), renamed, step("create-index", "renamed")},
			[]bool{false, true, true, true, true}, nil},
		{"begin and commit", "postgres",
			[]*migrationOperation{step("create-index", "t"), step("transaction-begin", "t"), step("create-index", "t"), step("transaction-end", "t"), explicit},
			nil, []bool{false, true, true, false, true}},
		{"mysql ignores case", "mysql",
			[]*migrationOperation{step("create-table", "Users"), step("create-index", "users")}, []bool{true, true}, nil},
		{"postgres keeps case", "postgres",
			[]*migrationOperation{step("create-table", "Users"), step("create-index", "users")}, []bool{true, false}, nil},
	} {
		annotateUnit(test.operations, false, test.dialect)
		for index, operation := range test.operations {
			if test.createdInUnit != nil && operation.CreatedInSameUnit != test.createdInUnit[index] {
				t.Errorf("%s: operation %d created in unit %v", test.name, index, operation.CreatedInSameUnit)
			}
			if test.inTransaction != nil && operation.InTransaction != test.inTransaction[index] {
				t.Errorf("%s: operation %d in transaction %v", test.name, index, operation.InTransaction)
			}
		}
	}
}

func TestIdentifiersAreQuotedPerDialect(t *testing.T) {
	for _, test := range []struct{ name, dialect, want string }{
		{"orders", "postgres", "orders"},
		{"Order", "postgres", `"Order"`},
		{"Order", "mysql", "`Order`"},
	} {
		if got := quoteIdentifier(someText(test.name), test.dialect); got != test.want {
			t.Errorf("%s %s: %s", test.dialect, test.name, got)
		}
	}
}
