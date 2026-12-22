package schemadrizzle

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"unicode"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

type readerCase struct {
	Program int    `json:"program"`
	Reader  string `json:"reader"`
	File    string `json:"file"`
	Start   int    `json:"start"`
	End     int    `json:"end"`
	Text    string `json:"text"`
	Want    any    `json:"want"`
}

// testdata/reader_cases.json holds the projects of the TypeScript schema reader tests and the table each reader call
// returned. Positions are UTF-16 offsets, which equal byte offsets here because the fixtures are ASCII.
func TestSchemaReadersEqualTypescriptTests(t *testing.T) {
	content, err := os.ReadFile("testdata/reader_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Programs []map[string]string `json:"programs"`
		Readers  []readerCase        `json:"readers"`
	}
	if err := json.Unmarshal(content, &cases); err != nil {
		t.Fatal(err)
	}
	for programIndex, files := range cases.Programs {
		project := testprogram.New(t, files)
		for _, test := range cases.Readers {
			if test.Program != programIndex {
				continue
			}
			node := testprogram.NodeAt(project.File(t, test.File), test.Start, test.End, func(node *ast.Node) bool {
				return ast.IsClassDeclaration(node) == (test.Reader == "typeormTable")
			})
			if node == nil {
				t.Errorf("%s %q: no node", test.File, test.Text)
				continue
			}
			got := readTable(test.Reader, node, project.Checker)
			if !reflect.DeepEqual(got, test.Want) {
				gotText, _ := json.Marshal(got)
				wantText, _ := json.Marshal(test.Want)
				t.Errorf("%s %q\n got %s\nwant %s", test.Reader, test.Text, gotText, wantText)
			}
		}
	}
}

func readTable(reader string, node *ast.Node, typeChecker *checker.Checker) any {
	var table *model.SchemaTable
	switch reader {
	case "typeormTable":
		table = TypeormTable(node, typeChecker)
	case "sequelizeTableOf":
		table = SequelizeTableOf(node, typeChecker)
	case "mongooseTableOf":
		table = MongooseTableOf(node, typeChecker)
	case "drizzleTableFromCall":
		table = DrizzleTableFromCall(node, typeChecker)
	case "drizzleColumn":
		column := DrizzleColumn(node, typeChecker)
		if column == nil {
			return nil
		}
		return map[string]any{"table": canonical(reflect.ValueOf(column.Table), "table"), "column": column.Column}
	}
	if table == nil {
		return nil
	}
	return canonical(reflect.ValueOf(table), "table")
}

// canonical writes a Go value as the TypeScript object reads in JSON: camel-case keys, no empty properties (except a
// false `complete`), maps as [key, value] pairs and files below the test folder.
func canonical(value reflect.Value, key string) any {
	switch typed := value.Interface().(type) {
	case *jskit.Map[string, *model.SchemaColumn]:
		pairs := []any{}
		for _, name := range typed.Keys() {
			column, _ := typed.Get(name)
			pairs = append(pairs, []any{name, canonical(reflect.ValueOf(column), "")})
		}
		return pairs
	}
	switch value.Kind() {
	case reflect.Pointer:
		if value.IsNil() {
			return nil
		}
		if value.Elem().Kind() == reflect.Bool {
			return value.Elem().Bool()
		}
		return canonical(value.Elem(), key)
	case reflect.Struct:
		object := map[string]any{}
		for index := range value.NumField() {
			name := []rune(value.Type().Field(index).Name)
			name[0] = unicode.ToLower(name[0])
			if property := canonical(value.Field(index), string(name)); property != nil {
				object[string(name)] = property
			}
		}
		return object
	case reflect.Slice:
		if value.IsNil() || value.Len() == 0 && key == "implicitColumns" {
			return nil
		}
		items := []any{}
		for index := range value.Len() {
			items = append(items, canonical(value.Index(index), ""))
		}
		return items
	case reflect.String:
		if value.String() == "" {
			return nil
		}
		if key == "file" {
			return strings.TrimPrefix(value.String(), testprogram.Root+"/")
		}
		return value.String()
	case reflect.Int:
		return float64(value.Int())
	case reflect.Bool:
		if !value.Bool() {
			return nil
		}
		return true
	}
	return nil
}
