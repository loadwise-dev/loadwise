package ormprisma

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func schemaProject(files map[string]string) vfs.FS {
	contents := map[string]string{}
	for name, text := range files {
		contents["/project/"+name] = text
	}
	return vfstest.FromMap(contents, true)
}

// testdata/schema_cases.json holds the calls the TypeScript Prisma schema tests made, with what TypeScript returned.
func TestPrismaSchemaEqualsTypescriptTests(t *testing.T) {
	content, err := os.ReadFile("testdata/schema_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Parse []struct {
			Sources []struct{ File, Text string } `json:"sources"`
			Want    any                           `json:"want"`
		} `json:"parse"`
		Load []struct {
			Files map[string]string `json:"files"`
			Want  any               `json:"want"`
		} `json:"load"`
		Find []struct {
			Files map[string]string `json:"files"`
			Want  []string          `json:"want"`
		} `json:"find"`
	}
	if err := json.Unmarshal(content, &cases); err != nil {
		t.Fatal(err)
	}
	check := func(label string, schema *model.PrismaSchema, want any) {
		t.Helper()
		var got any
		if schema != nil {
			got = canonicalSchema(reflect.ValueOf(schema), "")
		}
		if !reflect.DeepEqual(got, want) {
			gotText, _ := json.Marshal(got)
			wantText, _ := json.Marshal(want)
			t.Errorf("%s\n got %s\nwant %s", label, gotText, wantText)
		}
	}
	for _, test := range cases.Parse {
		sources := []schemaSource{}
		for _, source := range test.Sources {
			sources = append(sources, schemaSource{source.File, source.Text})
		}
		check(test.Sources[0].Text, parsePrismaSchema(sources), test.Want)
	}
	for index, test := range cases.Load {
		check("load "+string(rune('0'+index)), LoadPrismaSchema(schemaProject(test.Files), "/project"), test.Want)
	}
	for _, test := range cases.Find {
		found := findPrismaSchemaFiles(schemaProject(test.Files), "/project")
		for index := range found {
			found[index] = strings.TrimPrefix(found[index], "/project/")
		}
		if !slices.Equal(found, test.Want) {
			t.Errorf("schema files %q, want %q", found, test.Want)
		}
	}
}

// canonicalSchema writes a Go value as the TypeScript object reads in JSON: camel-case keys, no empty properties
// (except a false `complete`), maps as [key, value] pairs, sets as lists and files relative to the project.
func canonicalSchema(value reflect.Value, key string) any {
	switch typed := value.Interface().(type) {
	case *jskit.Map[string, *model.SchemaTable]:
		pairs := []any{}
		for _, name := range typed.Keys() {
			table, _ := typed.Get(name)
			pairs = append(pairs, []any{name, canonicalSchema(reflect.ValueOf(table), "")})
		}
		return pairs
	case *jskit.Map[string, *model.SchemaColumn]:
		pairs := []any{}
		for _, name := range typed.Keys() {
			column, _ := typed.Get(name)
			pairs = append(pairs, []any{name, canonicalSchema(reflect.ValueOf(column), "")})
		}
		return pairs
	case *jskit.Set[string]:
		names := []any{}
		for _, name := range typed.Values() {
			names = append(names, name)
		}
		return names
	}
	switch value.Kind() {
	case reflect.Pointer:
		if value.IsNil() {
			return nil
		}
		if value.Elem().Kind() == reflect.Bool {
			return value.Elem().Bool()
		}
		return canonicalSchema(value.Elem(), key)
	case reflect.Struct:
		object := map[string]any{}
		for index := range value.NumField() {
			name := []rune(value.Type().Field(index).Name)
			name[0] = unicode.ToLower(name[0])
			if property := canonicalSchema(value.Field(index), string(name)); property != nil {
				object[string(name)] = property
			}
		}
		return object
	case reflect.Slice:
		if value.IsNil() {
			return nil
		}
		items := []any{}
		for index := range value.Len() {
			items = append(items, canonicalSchema(value.Index(index), ""))
		}
		return items
	case reflect.String:
		if value.String() == "" {
			return nil
		}
		if key == "file" {
			return strings.TrimPrefix(value.String(), "/project/")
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
