package requestnode2

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestGraphqlResolverAndDataLoaderNames(t *testing.T) {
	for _, test := range []struct {
		source           string
		resolver, loader bool
	}{
		{"const userRESOLVERS = { User: { friends(item) { return db.find(item) } } }", true, false},
		{"const resolvers = { Query: { friends(parent) { return loader.load(parent) } } }", false, true},
		{"const fields = { User: { friends: root => makeDataLoader(root) } }", true, true},
		{"const fields = { User: { friends: Root => db.find(Root) } }", false, false},
		{"class User { @ResolveField() friends(@Parent() user) { return data.loadMany(user) } }", true, true},
	} {
		file := parseSequentialHttp(test.source)
		var resolver *ast.Node
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsArrowFunction(node) || ast.IsMethodDeclaration(node) {
				resolver = node
			}
		})
		if resolver == nil || isGraphqlFieldResolver(resolver) != test.resolver || usesDataLoader(resolver) != test.loader {
			t.Errorf("unexpected resolver or loader recognition in %s", test.source)
		}
	}
}

func TestGraphqlResolverLookupTables(t *testing.T) {
	const handlers = `
		type Handler = { lookup: (context: object, id: string) => Promise<unknown> };
		const CHILD_RESOLVERS: Record<string, Handler> = {
			sectionId: { lookup: async (context, id) => fetch(id) }
		};`
	cases := []struct {
		file, source string
		want         int
	}{
		{"table.ts", handlers, 0},
		{"number.ts", "const resolvers = { item: { read(ctx: object, id: number) { return fetch(String(id)) } } }", 0},
		{"field.ts", "const resolvers = { User: { read: (context: object, args: { id: string }) => fetch(args.id) } }", 1},
		{"unknown.ts", "const resolvers = { User: { read: (ctx, args) => fetch(args.id) } }", 1},
		{"parent.ts", "const resolvers = { User: { read: parent => fetch(parent.id) } }", 1},
		{"decorated.ts", "class User { @ResolveField() read(context: object, id: string) { return fetch(id) } }", 1},
	}
	files := make(map[string]string)
	for _, sample := range cases {
		files[sample.file] = "export {}; " + sample.source
	}
	project := testprogram.New(t, files)
	for _, sample := range cases {
		file := project.File(t, sample.file)
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		reports := 0
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.RuleID == "graphql-n-plus-one-resolver" {
				reports++
			}
		}
		callback := testprogram.Find(file, func(node *ast.Node) bool {
			return ast.IsMethodDeclaration(node) || ast.IsArrowFunction(node)
		})
		checkGraphqlNPlusOneResolver(callback, context)
		if reports != sample.want {
			t.Errorf("%s got %d reports, want %d", sample.file, reports, sample.want)
		}
	}
}

func TestGraphqlWrappedResolverCallbacks(t *testing.T) {
	for _, example := range []struct {
		body string
		want int
	}{
		{`const load = (() => fetch(parent.url)); return [];`, 0},
		{`const load = (function () { return fetch(parent.url) }) as Loader; return new DataLoader(load);`, 0},
		{`const load = (() => fetch(parent.url)); return () => load();`, 0},
		{`const load = (() => fetch(parent.url)); { const load = () => []; return load(); }`, 0},
		{`const load = (function* () { yield fetch(parent.url) }); return load();`, 0},
		{`const makeLoader = () => () => fetch(parent.url); return makeLoader();`, 0},
		{`const makeLoader = () => { return (function () { return fetch(parent.url) }); }; return makeLoader();`, 0},
		{`const makeLoader = () => () => fetch(parent.url); return makeLoader()();`, 1},
		{`const makeLoader = () => () => fetch(parent.url); const load = makeLoader(); return load();`, 1},
		{`const makeLoader = () => () => fetch(parent.url); const load = makeLoader(); return load;`, 0},
		{`const makeLoader = () => () => fetch(parent.url); const load = makeLoader(); return () => load();`, 0},
		{`const makeLoader = () => () => fetch(parent.url); const load = makeLoader(); { const load = () => []; return load(); }`, 0},
		{`const makeLoader = () => () => fetch(parent.url); let load = makeLoader(); load = () => []; return load();`, 0},
		{`const makeLoader = () => { return () => fetch(parent.url); }; return (makeLoader())();`, 1},
		{`const makeLoader = () => { const result = fetch(parent.url); return () => result; }; return makeLoader();`, 1},
		{`const load = (() => fetch(parent.url)); return (load)();`, 1},
		{`const load = () => fetch(parent.url); return load();`, 1},
		{`const result = (() => fetch(parent.url))(); return result;`, 1},
		{`return (() => fetch(parent.url))();`, 1},
	} {
		const fileName = "fields.ts"
		source := "const resolvers = { User: { friends(parent) { " + example.body + " } } }"
		project := testprogram.New(t, map[string]string{fileName: source})
		file := project.File(t, fileName)
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
		reports := 0
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.RuleID == "graphql-n-plus-one-resolver" {
				reports++
			}
		}
		checkGraphqlNPlusOneResolver(testprogram.Find(file, ast.IsMethodDeclaration), context)
		if reports != example.want {
			t.Errorf("%s: got %d reports, want %d", example.body, reports, example.want)
		}
	}
}

func TestMikroOrmOptionsAndTupleOrder(t *testing.T) {
	for _, test := range []struct {
		options string
		allowed bool
	}{
		{"{ refresh: (false), limit: 5 }", true},
		{"{ refresh: false, refresh: true }", false},
		{"{ ['populate']: [] }", false},
		{"{ ['disableIdentityMap']: false }", false},
		{"{ lockMode: undefined }", false},
		{"{ [option]: true }", false},
		{"{ ...opts }", false},
		{"{ '🔥': true }", true},
	} {
		if canBypassIdentityMap(ormReadExpression("("+test.options+")")) != test.allowed {
			t.Errorf("unexpected tracking for %s", test.options)
		}
	}
	for _, binding := range []string{"[rows, count]", "[, count]", "[...rows]", "[[row]]"} {
		file := parseSequentialHttp("async function run() { const " + binding + " = await (em.findAndCount(Entity, {})) }")
		var call *ast.Node
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				call = node
			}
		})
		rows := destructuredFindAndCountRows(awaitedResult(call))
		if (rows != nil) != (binding == "[rows, count]") {
			t.Errorf("unexpected rows for %s", binding)
		}
	}
}
