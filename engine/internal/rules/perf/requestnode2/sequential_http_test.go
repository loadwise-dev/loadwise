package requestnode2

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseSequentialHttp(source string) *ast.SourceFile {
	const fileName = "/http.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: fileName}, source, core.ScriptKindTS)
}

func TestSequentialHttpChainArguments(t *testing.T) {
	for _, test := range []struct {
		source   string
		awaited  bool
		expected []string
	}{
		{"await (fetch(url)).set('X-Cursor', next).then(parse)", true, []string{"url", "'X-Cursor'", "next", "parse"}},
		{"(await fetch(url)).json(extra)", true, []string{"url"}},
		{"fetch(url).then(parse)", false, []string{"url", "parse"}},
	} {
		file := parseSequentialHttp("async function run() { " + test.source + " }")
		var call *ast.Node
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "fetch" {
				call = node
				break
			}
		}
		if call == nil {
			t.Fatalf("missing fetch call in %s", test.source)
		}
		if isAwaitedRequest(call) != test.awaited {
			t.Errorf("awaited request mismatch for %s", test.source)
		}
		var got []string
		for _, argument := range requestChainArguments(call) {
			got = append(got, tsx.Text(file, argument))
		}
		if !slices.Equal(got, test.expected) {
			t.Errorf("%s: arguments %v, want %v", test.source, got, test.expected)
		}
	}
}

func TestSequentialHttpAwaitedServerCalls(t *testing.T) {
	const source = `
		async function load() { fetch(first); await fetch(second) }
		export async function getServerSideProps() { await fetch(third) }
	`
	for _, example := range []struct {
		fileName, directive string
		expected            []bool
	}{
		{"/repo/数据.ts", "", []bool{false, true, true}},
		{"/repo/数据.TsX", "", []bool{false, false, true}},
		{"/repo/page.jsx", "'use client';", []bool{false, false, false}},
	} {
		options := ast.SourceFileParseOptions{FileName: example.fileName, Path: tspath.Path(example.fileName)}
		file := parser.ParseSourceFile(options, example.directive+source, core.ScriptKindTSX)
		context := &rule.Context{File: file}
		var got []bool
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) {
				got = append(got, isAwaitedServerCall(node, context))
			}
		}
		if !slices.Equal(got, example.expected) {
			t.Errorf("%s: got %v, want %v", example.fileName, got, example.expected)
		}
	}
}

func TestSequentialHttpAssignmentTargets(t *testing.T) {
	file := parseSequentialHttp("({ next, cursor: state['page'].cursor, items: [, token, ...rest], ...other } = response); (() => { cache.value = 1 })()")
	var writes loopWrites
	collectLoopWrites(file.AsNode(), &writes, nil, nil)
	var names, paths []string
	for _, identifier := range writes.identifiers {
		names = append(names, identifier.name)
	}
	for _, member := range writes.members {
		paths = append(paths, member.path)
	}
	expected := []string{"next", "token", "rest", "other"}
	if !slices.Equal(names, expected) || !slices.Equal(paths, []string{"state.page.cursor", "cache.value"}) {
		t.Fatalf("names %v, paths %v", names, paths)
	}
	assigned := jskit.NewSet[string]()
	collectLoopNames(file.AsNode(), assigned)
	if !slices.Equal(assigned.Values(), expected) {
		t.Errorf("reassigned names %v, want %v", assigned.Values(), expected)
	}
}
