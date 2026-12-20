package coreresource

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func parseLeakSource(test *testing.T, source string) *ast.SourceFile {
	test.Helper()
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/leak.ts", Path: "/leak.ts"}, source, core.ScriptKindTS)
}

func findFirst(root *ast.Node, matches func(node *ast.Node) bool) *ast.Node {
	var found *ast.Node
	relmisc.WalkNodes(root, func(node *ast.Node) bool {
		if found == nil && matches(node) {
			found = node
		}
		return false
	}, nil)
	return found
}

func TestExitsBeforeRelease(test *testing.T) {
	cases := []struct {
		name     string
		source   string
		expected bool
	}{
		{"early return", "function run(pool) { const client = pool.connect(); if (x) return; client.release(); }", true},
		{"no exit", "function run(pool) { const client = pool.connect(); work(); client.release(); }", false},
		{"caught throw", "function run(pool) { const client = pool.connect(); try { throw 1; } catch {} client.release(); }", false},
		{"uncaught throw", "function run(pool) { const client = pool.connect(); throw 1; client.release(); }", true},
		{"return in nested function", "function run(pool) { const client = pool.connect(); const f = () => { return 1; }; client.release(); }", false},
		{"break stays inside loop", "function run(pool) { const client = pool.connect(); for (;;) { break; } client.release(); }", false},
	}
	for _, testCase := range cases {
		file := parseLeakSource(test, testCase.source)
		root := file.AsNode()
		statement := findFirst(root, ast.IsVariableStatement)
		release := findFirst(root, func(node *ast.Node) bool {
			return ast.IsCallExpression(node) && node.Expression().Kind == ast.KindPropertyAccessExpression && node.Expression().Name().Text() == "release"
		})
		container := ResourceScope(statement)
		if got := ExitsBeforeRelease(statement, release, container, nil); got != testCase.expected {
			test.Errorf("%s: ExitsBeforeRelease = %v, want %v", testCase.name, got, testCase.expected)
		}
	}
}

func TestResourceScope(test *testing.T) {
	file := parseLeakSource(test, "function run() { const a = 1; if (x) { let b = 2; var c = 3; } }")
	statements := []*ast.Node{}
	relmisc.WalkNodes(file.AsNode(), func(node *ast.Node) bool {
		if ast.IsVariableStatement(node) {
			statements = append(statements, node)
		}
		return false
	}, nil)
	body := findFirst(file.AsNode(), ast.IsBlock)
	// A block-scoped declaration lives in its own block; a var is visible in the whole function body.
	if got := ResourceScope(statements[0]); got != statements[0].Parent {
		test.Error("const resource scope must be its parent block")
	}
	if got := ResourceScope(statements[1]); got != statements[1].Parent {
		test.Error("let resource scope must be its parent block")
	}
	if got := ResourceScope(statements[2]); got != body {
		test.Error("var resource scope must be the function body")
	}
}
