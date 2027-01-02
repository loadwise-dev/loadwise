package ormcartesian2

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseAggregateOptions(source string) *ast.Node {
	const filename = "/aggregate.ts"
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: filename, Path: filename}, "const options = "+source, core.ScriptKindTS)
	return file.Statements.Nodes[0].AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0].Initializer()
}

func TestDistinctFields(t *testing.T) {
	for _, test := range []struct {
		source string
		want   []string
	}{
		{"{ distinct: ['z', `a`, 'z'] as const }", []string{"z", "a", "z"}},
		{"{ distinct: ['z', `a`, 'z'] as const, distinct: 'last' }", []string{"last"}},
		{"{ 'distinct': '🦷' }", []string{"🦷"}},
		{"{ distinct: ['a', other] }", nil},
		{"{ distinct: [] }", nil},
		{"{ distinct }", nil},
		{"{ ['distinct']: 'x' }", []string{"x"}},
		{"{ distinct: 'x', ...other }", nil},
		{"{ ...other, distinct: 'x' }", []string{"x"}},
		{"{ distinct: 'x', [key]: 'y' }", nil},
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
		{"{ include: { _count: {select: {z: true, 'a': false, z, ...extra, [k]: true, '': true}} } }", []string{}},
		{"{ include: { _count: {select: {a: false, b: true, c: {where: {}}, ['d']: true}} } }", []string{"b", "c", "d"}},
		{"{ include: { _count: {select: {a: true, a: false, b, c: enabled}} } }", []string{}},
		{"{ include: { _count: {select: {...other, a: false, a: true, b: true}} } }", []string{"a", "b"}},
		{"{ include: { _count: {select: {a: true, ...other}} } }", []string{}},
		{"{ select: { _count: {select: {a: true, b: true, ...{b: false, c: true}}} } }", []string{"a", "c"}},
		{"{ select: { _count: {select: {a: true, ...{...other, b: true}, c: true}}} } }", []string{"b", "c"}},
		{"{ select: { _count: true, _count: false } }", []string{}},
	} {
		got := countedRelations(relationCountProperty(parseAggregateOptions(test.source)))
		if !slices.Equal(got, test.want) || (got == nil) != (test.want == nil) {
			t.Errorf("countedRelations(%s) = %#v, want %#v", test.source, got, test.want)
		}
	}
}

func TestPrismaAggregatePages(t *testing.T) {
	const client = `export interface UserDelegate { findMany(options: object): Promise<object[]> }`
	const query = `import type {UserDelegate} from "@prisma/client";
		declare const users: UserDelegate;
		const pageSize = 0 as const, alias = pageSize, take = alias, omitted = undefined;
		let mutable = 0;
		users.findMany({distinct: "city", include: {_count: true}, `
	for _, sample := range []struct {
		options string
		want    []string
	}{
		{"take: 0", nil},
		{"take: -0 as const", nil},
		{"take", nil},
		{"take: pageSize", nil},
		{"take: alias", nil},
		{"take: omitted", []string{prismaDistinctRuleID}},
		{"take: mutable", []string{prismaDistinctRuleID, prismaRelationCountRuleID}},
		{"take, ...{ take: 3 }", []string{prismaDistinctRuleID, prismaRelationCountRuleID}},
		{"take: 3, ['take']: 0", nil},
		{"take: undefined", []string{prismaDistinctRuleID}},
		{"take: 0, take: -2", []string{prismaDistinctRuleID, prismaRelationCountRuleID}},
		{"take: 2, include: {_count: {select: {posts: false}}}", []string{prismaDistinctRuleID}},
		{"take: 5, include: {_count: {select: {posts: {where: {published: true}}}}}", []string{prismaDistinctRuleID, prismaRelationCountRuleID}},
	} {
		t.Run(sample.options, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"node_modules/@prisma/client/index.d.ts": client,
				"main.ts":                                query + sample.options + "})",
			})
			main := project.File(t, "main.ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, main, "perf")
			var got []string
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				got = append(got, report.RuleID)
				if report.RuleID == prismaRelationCountRuleID {
					for _, advice := range []string{"Paged User.findMany()", "SQL and execution plan", "filters", "zero", "same snapshot"} {
						if !strings.Contains(report.Message, advice) {
							t.Errorf("missing %q in relation count advice: %s", advice, report.Message)
						}
					}
				}
				if report.RuleID == prismaDistinctRuleID && (!strings.Contains(report.Message, "only when selecting exactly the distinct fields") ||
					!strings.Contains(report.Message, "which row wins per key")) {
					t.Errorf("distinct advice must account for the included relation counts: %s", report.Message)
				}
			}
			tsx.ForEachDescendant(main.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) {
					PrismaAggregatesCheck(context, node)
				}
			})
			if !slices.Equal(got, sample.want) {
				t.Fatalf("got %v, want %v", got, sample.want)
			}
		})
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
