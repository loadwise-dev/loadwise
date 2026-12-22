package schema

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type wantedSet struct {
	Values []string `json:"$set"`
}

type wantedTable struct {
	Opaque  bool `json:"opaque"`
	Indexes []struct {
		Keys    []struct{ Column string } `json:"keys"`
		Unique  bool                      `json:"unique"`
		Primary bool                      `json:"primary"`
		Method  string                    `json:"method"`
	} `json:"indexes"`
	Others []struct {
		Keys    []struct{ Column string } `json:"keys"`
		Unique  bool                      `json:"unique"`
		Partial bool                      `json:"partial"`
		Method  string                    `json:"method"`
	} `json:"others"`
	Mentioned         wantedSet `json:"mentioned"`
	ExpressionColumns wantedSet `json:"expressionColumns"`
	PatternColumns    wantedSet `json:"patternColumns"`
}

func wantedTableSummary(table wantedTable) string {
	summary := fmt.Sprintf("opaque %v", table.Opaque)
	for _, index := range table.Indexes {
		columns := []string{}
		for _, key := range index.Keys {
			columns = append(columns, key.Column)
		}
		summary += fmt.Sprintf("; index %q unique %v primary %v %s", columns, index.Unique, index.Primary, index.Method)
	}
	for _, index := range table.Others {
		columns := []string{}
		for _, key := range index.Keys {
			columns = append(columns, key.Column)
		}
		summary += fmt.Sprintf("; other %q unique %v partial %v %s", columns, index.Unique, index.Partial, index.Method)
	}
	return summary + fmt.Sprintf("; mentioned %q expression %q pattern %q", table.Mentioned.Values, table.ExpressionColumns.Values, table.PatternColumns.Values)
}

func tableSummary(table *model.MigrationTableEntry) string {
	summary := fmt.Sprintf("opaque %v", table.Opaque)
	for _, index := range table.Indexes {
		columns := []string{}
		for _, key := range index.Keys {
			columns = append(columns, key.Column)
		}
		summary += fmt.Sprintf("; index %q unique %v primary %v %s", columns, index.Unique, index.Primary, index.Method)
	}
	for _, index := range table.Others {
		columns := []string{}
		for _, key := range index.Keys {
			columns = append(columns, key.Column)
		}
		summary += fmt.Sprintf("; other %q unique %v partial %v %s", columns, index.Unique, index.Partial, index.Method)
	}
	return summary + fmt.Sprintf("; mentioned %q expression %q pattern %q", table.Mentioned.Values(), table.ExpressionColumns.Values(), table.PatternColumns.Values())
}

// testdata/migration_index_cases.json holds the projects of the TypeScript migrationIndexes tests and its results.
func TestMigrationIndexesEqualTypescriptTests(t *testing.T) {
	content, err := os.ReadFile("testdata/migration_index_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Files map[string]string    `json:"files"`
		Want  [][2]json.RawMessage `json:"want"`
	}
	if err := json.Unmarshal(content, &cases); err != nil {
		t.Fatal(err)
	}
	for index, test := range cases {
		files := map[string]string{}
		for name, text := range test.Files {
			files["/project/"+name] = text
		}
		tables := scanMigrations(vfstest.FromMap(files, false), "/project").Tables
		got, want := []string{}, []string{}
		for _, name := range tables.Keys() {
			entry, _ := tables.Get(name)
			got = append(got, name+": "+tableSummary(entry))
		}
		for _, pair := range test.Want {
			var name string
			var table wantedTable
			if err := json.Unmarshal(pair[0], &name); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(pair[1], &table); err != nil {
				t.Fatal(err)
			}
			want = append(want, name+": "+wantedTableSummary(table))
		}
		if !slices.Equal(got, want) {
			t.Errorf("case %d:\n got %q\nwant %q", index, got, want)
		}
	}
}
