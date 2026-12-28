package relmisc

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func walkRoot(source string) *ast.Node {
	const filename = "/project/walk.ts"
	options := ast.SourceFileParseOptions{FileName: filename, Path: filename}
	return parser.ParseSourceFile(options, source, core.ScriptKindTS).AsNode()
}

func TestWalkNodesOrderPruningAndEarlyExit(test *testing.T) {
	root := walkRoot("one(two(), three); { skipThis(); } four(); unreachable();")
	var names []string
	WalkNodes(root, func(node *ast.Node) bool {
		if !ast.IsIdentifier(node) {
			return false
		}
		names = append(names, node.Text())
		return node.Text() == "four"
	}, ast.IsBlock)
	if expected := []string{"one", "two", "three", "four"}; !slices.Equal(names, expected) {
		test.Fatalf("visited %q, want %q", names, expected)
	}
}

func BenchmarkWalkNodes(benchmark *testing.B) {
	root := walkRoot(strings.Repeat("function run(input) { return wrap(input.value, other(input)); }\n", 100))
	benchmark.ReportAllocs()
	for benchmark.Loop() {
		WalkNodes(root, func(*ast.Node) bool { return false }, nil)
	}
}
