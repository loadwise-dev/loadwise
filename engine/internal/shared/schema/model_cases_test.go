package schema

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// recordedTable is a table as the TypeScript tests held it: its columns are a list of [name, column] pairs.
type recordedTable struct {
	model.SchemaTable
	Columns struct {
		Entries [][2]json.RawMessage `json:"$map"`
	} `json:"columns"`
}

func (recorded *recordedTable) table(t *testing.T) *model.SchemaTable {
	t.Helper()
	table := recorded.SchemaTable
	table.Columns = jskit.NewMap[string, *model.SchemaColumn]()
	for _, entry := range recorded.Columns.Entries {
		var name string
		var column model.SchemaColumn
		if err := json.Unmarshal(entry[0], &name); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(entry[1], &column); err != nil {
			t.Fatal(err)
		}
		table.Columns.Set(name, &column)
	}
	return &table
}

// testdata/model_cases.json holds the coverage, patternIndex, expressionIndex and fixFor calls the TypeScript schema
// tests made, with what TypeScript returned.
func TestModelLookupsEqualTypescriptTests(t *testing.T) {
	content, err := os.ReadFile("testdata/model_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Function string            `json:"fn"`
		Table    recordedTable     `json:"table"`
		Args     []json.RawMessage `json:"args"`
		Want     json.RawMessage   `json:"want"`
		Error    string            `json:"error"`
	}
	if err := json.Unmarshal(content, &cases); err != nil {
		t.Fatal(err)
	}
	decode := func(raw json.RawMessage, into any) {
		if err := json.Unmarshal(raw, into); err != nil {
			t.Fatal(err)
		}
	}
	for index, test := range cases {
		table := test.Table.table(t)
		var got any
		switch test.Function {
		case "coverage":
			var column string
			decode(test.Args[0], &column)
			got = string(Coverage(table, column))
		case "patternIndex":
			var column string
			var options struct{ Prefix bool }
			decode(test.Args[0], &column)
			if len(test.Args) > 1 {
				decode(test.Args[1], &options)
			}
			got = PatternIndex(table, column, options.Prefix)
		case "expressionIndex":
			var expression string
			decode(test.Args[0], &expression)
			got = ExpressionIndex(table, expression)
		case "fixFor":
			var columns []string
			var orm model.SchemaOrm
			decode(test.Args[0], &columns)
			decode(test.Args[1], &orm)
			if test.Error != "" {
				if !panics(func() { FixFor(table, columns, orm) }) {
					t.Errorf("case %d: %s is not refused", index, orm)
				}
				continue
			}
			fix := FixFor(table, columns, orm)
			got = map[string]any{"suggestion": fix.Suggestion, "sql": fix.SQL, "name": fix.Name}
		}
		var want any
		decode(test.Want, &want)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("case %d: %s(%s) = %v, want %v", index, test.Function, test.Args, got, want)
		}
	}
}

func panics(call func()) (panicked bool) {
	defer func() { panicked = recover() != nil }()
	call()
	return false
}

// The snapshot lookup cases of the TypeScript index-rules snapshot tests.
func TestSnapshotTableEntryMatchesQualifiedNames(t *testing.T) {
	for _, test := range []struct {
		keys []string
		name string
		want string
	}{
		{nil, "constructor", ""},
		{nil, "__proto__", ""},
		{[]string{"constructor"}, "constructor", "constructor"},
		{[]string{"public.toString"}, "toString", "public.toString"},
		{[]string{"shop.__proto__"}, "__proto__", "shop.__proto__"},
		{[]string{"shop.orders"}, "orders", "shop.orders"},
		{[]string{"shop.orders.open"}, "orders.open", "shop.orders.open"},
		{[]string{"shop.orders.open"}, "open", ""},
		{[]string{"shop.orders.open", "shop.open"}, "open", "shop.open"},
		{[]string{"sales.orders"}, "orders", "sales.orders"},
		{[]string{"sales.orders", "public.orders"}, "orders", "public.orders"},
		{[]string{"sales.orders", "audit.orders"}, "orders", ""},
		{[]string{"sales.orders", "audit.orders", "raw.orders"}, "orders", ""},
		{[]string{"sales.customer_orders"}, "orders", ""},
	} {
		tables := jskit.NewMap[string, *model.SnapshotTable]()
		entries := map[string]*model.SnapshotTable{}
		for _, key := range test.keys {
			entries[key] = &model.SnapshotTable{}
			tables.Set(key, entries[key])
		}
		got := SnapshotTableEntry(&model.SchemaSnapshot{Tables: tables}, test.name, nil)
		if want := entries[test.want]; got != want {
			t.Errorf("%v: %s matched the wrong entry", test.keys, test.name)
		}
	}
}

func TestFindProjectRootStopsAtTheNearestManifestAndTheTemporaryFolder(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "lib", "schema")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := FindProjectRoot(osvfs.FS(), filepath.ToSlash(root)); got != filepath.ToSlash(root) {
		t.Errorf("a folder below the temporary folder without a manifest: %s", got)
	}
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, start := range []string{nested, filepath.Join(nested, "analyze.cjs")} {
		if got := FindProjectRoot(osvfs.FS(), filepath.ToSlash(start)); got != filepath.ToSlash(root) {
			t.Errorf("%s: root %s, want %s", start, got, root)
		}
	}
}
