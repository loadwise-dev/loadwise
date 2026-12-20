package queryloopsquery

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseQuerySource(source string) *ast.SourceFile {
	const fileName = "/query.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: fileName}, source, core.ScriptKindTS)
}

// findCall returns the first call expression whose text starts with prefix.
func findCall(t *testing.T, file *ast.SourceFile, prefix string) *ast.Node {
	t.Helper()
	var found *ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if found == nil && ast.IsCallExpression(node) && len(tsx.Text(file, node)) >= len(prefix) && tsx.Text(file, node)[:len(prefix)] == prefix {
			found = node
		}
	})
	if found == nil {
		t.Fatalf("no call starts with %q", prefix)
	}
	return found
}

func TestClientSideQueryFilter(t *testing.T) {
	for _, test := range []struct {
		source string
		field  string
		value  any
		found  bool
	}{
		{"const x = rows.filter((row) => row.status === 'open');", "status", "open", true},
		{"const x = rows.filter((row) => 3 === row.count);", "count", 3.0, true},
		{"const x = rows.filter((row) => row.score === -2.5);", "score", -2.5, true},
		{"const x = rows.filter((row) => row.done === true);", "done", true, true},
		{"const x = rows.filter((row) => row.done !== true);", "", nil, false},
		{"const x = rows.filter((row) => { return row.kind === 'a'; });", "kind", "a", true},
		{"const x = rows.filter((row) => { log(); return row.kind === 'a'; });", "", nil, false},
		{"const x = rows.filter(async (row) => row.kind === 'a');", "", nil, false},
		{"const x = rows.filter((row = 1) => row.kind === 'a');", "", nil, false},
		{"const x = rows.filter((row) => row.kind === other.kind);", "", nil, false},
		{"rows.filter((row) => row.kind === 'a');", "", nil, false},
	} {
		file := parseQuerySource(test.source)
		call := findCall(t, file, "rows.filter")
		result := ClientSideQuery(call.Expression().Expression(), nil)
		if (result != nil) != test.found {
			t.Errorf("%s: found %v, want %v", test.source, result != nil, test.found)
			continue
		}
		if result != nil && (result.Field != test.field || result.Value != test.value || result.Method.Text() != "filter") {
			t.Errorf("%s: got %+v, want field %q value %v", test.source, result, test.field, test.value)
		}
	}
}

func TestFirstElementReadAndDiscardedValue(t *testing.T) {
	for _, test := range []struct {
		source string
		read   bool
	}{
		{"const row = (await load())[0];", true},
		{"const name = (await load())[0].name;", true},
		{"(await load())[0] = 1;", false},
		{"(await load())[0].name = 'x';", false},
		{"delete (await load())[0].name;", false},
		{"(await load())[0];", false},
		{"void (await load())[0];", false},
		{"const row = (await load())[1];", false},
		{"const row = (await load())['0'];", false},
	} {
		file := parseQuerySource(test.source)
		// The receiver of the element access is the awaited expression, not the call.
		receiver := AwaitedResult(findCall(t, file, "load("))
		if receiver == nil {
			t.Errorf("%s: the call must be awaited", test.source)
			continue
		}
		if (FirstElementRead(receiver) != nil) != test.read {
			t.Errorf("%s: read %v, want %v", test.source, FirstElementRead(receiver) != nil, test.read)
		}
	}
}

func TestAwaitedResultAndChainedMethod(t *testing.T) {
	file := parseQuerySource("async function run() { const a = await (load()); }")
	if AwaitedResult(findCall(t, file, "load(")) == nil {
		t.Errorf("await (load()) must be an awaited result")
	}
	if ChainedMethod(findCall(t, file, "load(")) != nil {
		t.Errorf("an awaited call is not a chained receiver")
	}
	chain := parseQuerySource("const b = load().then(done);")
	inner := findCall(t, chain, "load()").Expression().Expression()
	if ChainedMethod(inner) == nil {
		t.Errorf("load().then(done) must be a chained method of load()")
	}
	if AwaitedResult(inner) != nil {
		t.Errorf("a chain has no await")
	}
}

func TestConstantFoldingHelpers(t *testing.T) {
	file := parseQuerySource("'use strict'; 'other'; run();")
	if !hasUseStrictDirective(tsx.Statements(file.AsNode())) {
		t.Errorf("a leading use strict directive must be found")
	}
	file = parseQuerySource("run(); 'use strict';")
	if hasUseStrictDirective(tsx.Statements(file.AsNode())) {
		t.Errorf("a directive after code is not a directive")
	}
}
