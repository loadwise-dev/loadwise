package pgquery

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

type migrationCase struct {
	parseCase
	Offsets  string   `json:"offsets"`
	Defaults []string `json:"defaults"`
}

// containsTokens reports whether part appears as a contiguous run of whole's tokens.
func containsTokens(whole []any, part []any) bool {
	for start := 0; start+len(part) <= len(whole); start++ {
		if reflect.DeepEqual(whole[start:start+len(part)], part) {
			return true
		}
	}
	return false
}

// TestParseSyncEqualsNodeOnMigrations compares with testdata/migration_cases.json, written by
// testdata/generate-migrations.mjs from the SQL the checkPostgresUnit goldens record: the trees must match Node's,
// including the UTF-8 byte locations, and each recorded column default must be a subtree of the Go tree.
func TestParseSyncEqualsNodeOnMigrations(t *testing.T) {
	requireWasm(t)
	content, err := os.ReadFile("testdata/migration_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []migrationCase
	if err := json.Unmarshal(content, &cases); err != nil {
		t.Fatal(err)
	}
	differ := 0
	for _, expected := range cases {
		if expected.Offsets == "differ" {
			differ++
		}
		tree, err := ParseSync(expected.Query)
		if expected.Tree == nil {
			if err == nil || err.Error() != *expected.Error {
				t.Errorf("%q: error %v, want %q", expected.Query, err, *expected.Error)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: unexpected error %v", expected.Query, err)
			continue
		}
		tokens := jsonTokens(t, tree)
		if !reflect.DeepEqual(tokens, jsonTokens(t, *expected.Tree)) {
			t.Errorf("%q: tree\n%s\nwant\n%s", expected.Query, tree, *expected.Tree)
			continue
		}
		for _, subtree := range expected.Defaults {
			if !containsTokens(tokens, jsonTokens(t, subtree)) {
				t.Errorf("%q: default %s is not in the tree", expected.Query, subtree)
			}
		}
	}
	if differ == 0 {
		t.Error("no case has byte locations that differ from UTF-16 offsets")
	}
}
