package ormcartesian2

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func includesTestExpression(test *testing.T, source string) *ast.Node {
	test.Helper()
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/includes.ts", Path: "/includes.ts"}, "const value = "+source+";", core.ScriptKindTS)
	if len(file.Diagnostics()) != 0 {
		test.Fatalf("invalid source %q", source)
	}
	return file.Statements.Nodes[0].AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0].Initializer()
}

func TestCartesianRelationPaths(test *testing.T) {
	paths := includesTestExpression(test, "['items.child', 'other', 'items.more', 'items.child', '', '__proto__.x', 'items..nested', dynamic]")
	tree := relationTree(paths, nil, stringLiteralValue)
	if !slices.Equal(tree.Keys(), []string{"items", "other", "__proto__"}) {
		test.Fatalf("root order %q", tree.Keys())
	}
	items, ok := tree.Get("items")
	if !ok || !slices.Equal(items.Keys(), []string{"child", "more", ""}) {
		test.Fatalf("unexpected children of items: %v", items)
	}
	if value, ok := stringLiteralValue(includesTestExpression(test, "('' as const)")); !ok || value != "" {
		test.Fatal("empty literal must remain distinct from undefined")
	}
}

func TestCartesianChainOrder(test *testing.T) {
	call := includesTestExpression(test, "(repo.createQueryBuilder('x')!).innerJoin('x.name','n').leftJoinAndSelect('n.list','l')")
	var methods []string
	for _, step := range chainCalls(call) {
		methods = append(methods, step.Expression().Name().Text())
	}
	if !slices.Equal(methods, []string{"createQueryBuilder", "innerJoin", "leftJoinAndSelect"}) {
		test.Fatalf("methods %q", methods)
	}
	if index, ok := sequelizeFindMethod("findByPk"); !ok || index != 1 {
		test.Fatal("findByPk options follow the key")
	}
}

func TestCartesianFilterOnlyIncludes(test *testing.T) {
	where := includesTestExpression(test, "{[Op.or]: [{'$posts.id$': 1}, {'$tags_2.key$': 2}]}")
	for _, example := range []struct {
		source string
		want   bool
	}{
		{"[{as:'posts',attributes:[]},{association:'tags_2',attributes:[]}]", true},
		{"[{as:'posts',attributes:[],include:{attributes:['id']}}]", false},
		{"[{as:'posts',as:'tags_2',attributes:[]}]", false},
		{"[{as:'posts',association:dynamic,attributes:[]}]", false},
		{"[{as:'missing',attributes:[]}]", false},
		{"[{as:'posts',attributes:[],...other}]", false},
	} {
		if got := filterOnlyIncludes(includesTestExpression(test, example.source), where); got != example.want {
			test.Errorf("%s gave %v", example.source, got)
		}
	}
	invalid := includesTestExpression(test, "{'$posts.id$': 1, '$téxt.key$': 2}")
	if filterOnlyIncludes(includesTestExpression(test, "[{as:'posts', attributes:[]}]"), invalid) {
		test.Fatal("a non-ASCII alias should not match JavaScript word characters")
	}
}

func TestCartesianPlainWhereField(test *testing.T) {
	for _, example := range []struct {
		source string
		want   bool
	}{
		{"{[name]:true, posts:1}", true},
		{"{posts:1,posts:2}", false},
		{"{posts:1,other}", false},
		{"{...other,posts:1}", false},
	} {
		if got := plainWhereField(includesTestExpression(test, example.source), "posts") != nil; got != example.want {
			test.Errorf("%s gave %v", example.source, got)
		}
	}
}

func TestSequelizeFilterJoinsWithOverriddenOptions(t *testing.T) {
	const associations = `[{ association: "posts", attributes: [] }, { association: "tags", attributes: [] }]`
	const source = `import { Model } from "sequelize";
	class Post {}
	class Tag {}
	class Owner extends Model { posts!: Post[]; tags!: Tag[] }
	declare const options: object;
	declare const or: symbol;
	Owner.findAll({ where: { [or]: [{ "$posts.id$": 1 }, { "$tags.id$": 2 }] }, include: ASSOCIATIONS, ...options });
	Owner.findAll({ where: { "$posts.id$": 1, "$tags.id$": 2 }, include: ASSOCIATIONS, ...{ where: {} } });
	Owner.findAll({ where: { "$posts.id$": 1, "$tags.id$": 2 }, include: ASSOCIATIONS, ...{ include: [] } });
	Owner.findAll({ ...options, where: { "$posts.id$": 1, "$tags.id$": 2 }, include: ASSOCIATIONS });
	Owner.findAll({ include: [{ association: "posts" }, { association: "tags" }] });`
	project := testprogram.New(t, map[string]string{
		"main.ts":                           strings.ReplaceAll(source, "ASSOCIATIONS", associations),
		"node_modules/sequelize/index.d.ts": "export class Model { static findAll(options: object): Promise<unknown[]> }",
	})
	main := project.File(t, "main.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, main, "perf")
	var contextual []bool
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		contextual = append(contextual, report.ContextualReason != "")
	}
	tsx.ForEachDescendant(main.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			CartesianIncludesCheck(context, node)
		}
	})
	if want := []bool{true, false, true, false}; !slices.Equal(contextual, want) {
		t.Errorf("contextual joins = %v, want %v", contextual, want)
	}
}
