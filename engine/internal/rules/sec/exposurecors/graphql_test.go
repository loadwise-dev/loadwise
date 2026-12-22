package exposurecors

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseGraphqlTest(source string) *ast.SourceFile {
	const fileName = "/graphql.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: fileName}, source, core.ScriptKindTS)
}

func TestGraphqlNamesLimit(t *testing.T) {
	for _, test := range []struct {
		options string
		want    bool
	}{
		{`{ typeDefs: "type Query { depth: Int }", "resolvers": { cost: getCost } }`, false},
		{`{ /* queryCost */ schema: "cost", plugins: ["armor"] }`, false},
		{`{ "DEPTHLimit": 5 }`, true},
		{`{ validationRules: [rules["queryCost"]] }`, true},
		{`{ validationRules: [rules["query"], complexityRule(4)] }`, true},
		{`{ plugins: [useArmor()] }`, true},
	} {
		file := parseGraphqlTest("createYoga(" + test.options + ")")
		options := astkit.Argument(file.Statements.Nodes[0].Expression(), 0)
		if got := namesLimit(options); got != test.want {
			t.Errorf("namesLimit(%s) = %t, want %t", test.options, got, test.want)
		}
	}
}

func TestGraphqlServerOptions(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{`new ApolloServer({ introspection: true })`, true},
		{`new (ApolloServer)({ introspection: true })`, false},
		{`app.register(mercurius, { introspection: true })`, true},
		{`graphql.createYoga({ introspection: true })`, true},
		{`GraphQLModule.forRootAsync({ useFactory: () => { return ({ introspection: true }) } })`, true},
		{`GraphQLModule.forRootAsync({ useFactory: () => ({ nested: { introspection: true } }) })`, false},
	} {
		var literal *ast.Node
		tsx.ForEachDescendant(parseGraphqlTest(test.source).AsNode(), func(node *ast.Node) {
			if ast.IsPropertyAssignment(node) && node.Name().Text() == "introspection" {
				literal = tsx.Parent(node)
			}
		})
		if literal == nil || isServerOptions(literal, nil) != test.want {
			t.Errorf("expected isServerOptions = %t for %s", test.want, test.source)
		}
	}
}

func TestGraphqlFormatterStackReadOrder(t *testing.T) {
	file := parseGraphqlTest(`function formatError(error, errors) {
		delete error.stack;
		error.stack = undefined;
		if (error.stack) log(error.stack);
		const local = error.stack;
		return [error.stack ? error.originalError.stack : "", errors.map(e => e.stack), errors.flatMap(e => e.stack)];
	}`)
	formatter := file.Statements.Nodes[0]
	reads := stackReads(formatter.Body(), nil)
	want := []bool{false, false, false, false, false, false, true, true, true}
	if len(reads) != len(want) {
		t.Fatalf("found %d stack reads, want %d", len(reads), len(want))
	}
	for i, read := range reads {
		if got := reachesResult(read, formatter); got != want[i] {
			t.Errorf("read %d: reachesResult = %t, want %t", i, got, want[i])
		}
	}
}

func TestGraphqlEffectiveOption(t *testing.T) {
	for _, test := range []struct {
		tail string
		want bool
	}{
		{"...options", true},
		{"maskedErrors: true", false},
		{"...{ maskedErrors: true }", false},
	} {
		file := parseGraphqlTest("createYoga({ maskedErrors: false, " + test.tail + " })")
		options := astkit.Argument(file.Statements.Nodes[0].Expression(), 0)
		if got := isEffective(options, "maskedErrors", options.Properties()[0], nil); got != test.want {
			t.Errorf("maskedErrors before %q: effective = %t, want %t", test.tail, got, test.want)
		}
	}
}
