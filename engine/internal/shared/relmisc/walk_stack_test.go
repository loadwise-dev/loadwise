package relmisc

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestWalkNodesStackGrowth(test *testing.T) {
	root := walkRoot(strings.Repeat("value + ", 64) + "last; " + strings.Repeat("next(); ", 32))
	// The same node in two sibling positions must be visited twice.
	statements := root.Statements()
	statements[2] = statements[1]
	var want, got []*ast.Node
	tsx.ForEachDescendant(root, func(node *ast.Node) { want = append(want, node) })
	WalkNodes(root, func(node *ast.Node) bool {
		got = append(got, node)
		return false
	}, nil)
	if !slices.Equal(got, want) {
		test.Fatalf("preorder differs after stack growth, visited %d nodes, want %d", len(got), len(want))
	}
}

func TestWalkNodesVisitorPanic(test *testing.T) {
	root := walkRoot("first(); second();")
	defer func() {
		if recovered := recover(); recovered != root {
			test.Fatalf("visitor panic changed or swallowed, got %T", recovered)
		}
	}()
	WalkNodes(root, func(node *ast.Node) bool { panic(node) }, nil)
}

func BenchmarkWalkNodesStack(benchmark *testing.B) {
	for _, sample := range []struct {
		name   string
		source string
		stop   bool
	}{
		{"EarlyExit", "run();", true},
		{"Short", "function run(input) { return wrap(input.value, other(input)); }", false},
		{"Wide", strings.Repeat("run(input); ", 128), false},
		{"Deep", strings.Repeat("value + ", 256) + "last;", false},
	} {
		benchmark.Run(sample.name, func(benchmark *testing.B) {
			root := walkRoot(sample.source)
			visit := func(*ast.Node) bool { return sample.stop }
			benchmark.ReportAllocs()
			for benchmark.Loop() {
				WalkNodes(root, visit, nil)
			}
		})
	}
}
