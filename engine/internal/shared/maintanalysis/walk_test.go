package maintanalysis

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestWalkNodesMatchesCompilerOrder(test *testing.T) {
	javascript := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/cast.js", Path: "/cast.js"},
		"const text = /** @type {string} */ (lookup(key)); after(text);", core.ScriptKindJS)
	for _, source := range []*ast.SourceFile{
		javascript,
		parseSource("export const view = <div>{items.map(item => <p>{item}</p>)}</div>", "view.tsx"),
		parseSource("one(two(), three); { nested(); } four();", "walk.ts"),
	} {
		expected := tsx.Preorder(source)
		var walked, searched []*ast.Node
		WalkNodes(source.AsNode(), func(node *ast.Node) { walked = append(walked, node) })
		stopped := SearchNodes(source.AsNode(), func(node *ast.Node) model.WalkStep {
			searched = append(searched, node)
			return model.WalkStepContinue
		})
		if stopped || !slices.Equal(walked, expected) || !slices.Equal(searched, expected) {
			test.Errorf("walk or search differs from compiler order for %s", source.FileName())
		}
	}
}

func TestSearchNodesPrunesOnlySelectedSubtreeAndStops(test *testing.T) {
	source := parseSource("one(two(), three); { skipThis(); } four(); unreachable();", "walk.ts")
	var names []string
	stopped := SearchNodes(source.AsNode(), func(node *ast.Node) model.WalkStep {
		if ast.IsBlock(node) {
			return model.WalkStepSkipChildren
		}
		if ast.IsIdentifier(node) {
			names = append(names, node.Text())
			if node.Text() == "four" {
				return model.WalkStepStop
			}
		}
		return model.WalkStepContinue
	})
	if !stopped || !slices.Equal(names, []string{"one", "two", "three", "four"}) {
		test.Fatalf("visited %q, stopped %v", names, stopped)
	}
}

func BenchmarkWalkNodes(benchmark *testing.B) {
	root := parseSource(strings.Repeat("function run(input) { return wrap(input.value, other(input)); }\n", 100), "walk.ts").AsNode()
	benchmark.ReportAllocs()
	for benchmark.Loop() {
		WalkNodes(root, func(*ast.Node) {})
	}
}

func BenchmarkSearchNodes(benchmark *testing.B) {
	root := parseSource(strings.Repeat("one(two(), three); { skipThis(); } four();\n", 100), "search.ts").AsNode()
	benchmark.ReportAllocs()
	for benchmark.Loop() {
		SearchNodes(root, func(node *ast.Node) model.WalkStep {
			if ast.IsBlock(node) {
				return model.WalkStepSkipChildren
			}
			return model.WalkStepContinue
		})
	}
}
