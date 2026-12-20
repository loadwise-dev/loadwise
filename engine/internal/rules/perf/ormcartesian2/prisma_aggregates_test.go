package ormcartesian2

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func parseAggregateOptions(source string) *ast.Node {
	const filename = "/aggregate.ts"
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: filename, Path: filename}, "const options = "+source, core.ScriptKindTS)
	return file.Statements.Nodes[0].AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0].Initializer()
}

func TestSplitTopLevel(t *testing.T) {
	for _, test := range []struct {
		input string
		want  []string
	}{
		{"", []string{""}},
		{"a,,", []string{"a", "", ""}},
		{"名💡(length: 10, sort: nested(x,y)), a, b", []string{"名💡(length: 10, sort: nested(x,y))", " a", " b"}},
		{"a),b(,c", []string{"a),b(", "c"}},
	} {
		if got := splitTopLevel(test.input); !slices.Equal(got, test.want) {
			t.Errorf("splitTopLevel(%q) = %q, want %q", test.input, got, test.want)
		}
	}
}

func TestDistinctFields(t *testing.T) {
	for _, test := range []struct {
		source string
		want   []string
	}{
		{"{ distinct: ['z', `a`, 'z'] as const, distinct: 'ignored' }", []string{"z", "a", "z"}},
		{"{ 'distinct': '🦷' }", []string{"🦷"}},
		{"{ distinct: ['a', other] }", nil},
		{"{ distinct: [] }", nil},
		{"{ distinct }", nil},
		{"{ ['distinct']: 'x' }", nil},
	} {
		got := distinctFields(optionProperty(parseAggregateOptions(test.source), "distinct"))
		if !slices.Equal(got, test.want) || (got == nil) != (test.want == nil) {
			t.Errorf("distinctFields(%s) = %#v, want %#v", test.source, got, test.want)
		}
	}
}

func TestCountedRelations(t *testing.T) {
	for _, test := range []struct {
		source string
		want   []string
	}{
		{"{ select: { _count: true }, include: { _count: false } }", nil},
		{"{ include: { _count: false } }", []string{}},
		{"{ include: { _count: {select: {z: true, 'a': false, z, ...extra, [k]: true, '': true}} } }", []string{"z", "a", "z"}},
	} {
		got := countedRelations(relationCountProperty(parseAggregateOptions(test.source)))
		if !slices.Equal(got, test.want) || (got == nil) != (test.want == nil) {
			t.Errorf("countedRelations(%s) = %#v, want %#v", test.source, got, test.want)
		}
	}
}

func TestPrimaryKeyOf(t *testing.T) {
	models := jskit.NewMap[string, *model.SchemaTable]()
	table := &model.SchemaTable{Indexes: []model.SchemaIndex{
		{Unique: true, Keys: []model.SchemaIndexKey{{Column: "id"}}},
		{Primary: true, Keys: []model.SchemaIndexKey{{Column: "tenant"}, {Column: "code"}}},
		{Primary: true, Keys: []model.SchemaIndexKey{{Column: "ignored"}}},
	}}
	models.Set("Item", table)
	prismaSchema := &model.PrismaSchema{Models: models}
	if got := primaryKeyOf(prismaSchema, "Item"); !slices.Equal(got, []string{"tenant", "code"}) {
		t.Fatalf("primary key order = %q", got)
	}
	table.Indexes[1].Keys[0] = model.SchemaIndexKey{Expression: "lower(tenant)"}
	if primaryKeyOf(prismaSchema, "Item") != nil || primaryKeyOf(prismaSchema, "Missing") != nil || primaryKeyOf(nil, "Item") != nil {
		t.Fatal("incomplete or absent primary key should be undefined")
	}
}
