package requestnode2

import (
	"testing"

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
