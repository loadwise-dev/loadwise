package requestforgerycollection

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parse(source string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/test.ts", Path: "/test.ts"}, source, core.ScriptKindTS)
}

func firstOfKind(file *ast.SourceFile, kinds ...ast.Kind) *ast.Node {
	var found *ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		for _, kind := range kinds {
			if found == nil && node.Kind == kind {
				found = node
			}
		}
	})
	return found
}

func TestNameBeforeSuffix(test *testing.T) {
	cases := []struct {
		source string
		want   string
	}{
		{"`${name}`", "name"},
		{"`${name}.txt`", "name"},
		{"`${name}/x`", ""},
		{"`${name}\\\\x`", ""},
		{"`a${name}`", ""},
		{"`${a}${b}`", ""},
		{"name + '.txt'", "name"},
		{"name + '/x'", ""},
		{"name + other", ""},
		{"name - '.txt'", ""},
		{"name", ""},
	}
	for _, testCase := range cases {
		file := parse("x = " + testCase.source)
		assignment := firstOfKind(file, ast.KindBinaryExpression)
		expression := assignment.AsBinaryExpression().Right
		got := NameBeforeSuffix(expression)
		switch {
		case testCase.want == "" && got != nil:
			test.Errorf("%s: got %q, want undefined", testCase.source, got.Text())
		case testCase.want != "" && (got == nil || got.Text() != testCase.want):
			test.Errorf("%s: got %v, want %q", testCase.source, got, testCase.want)
		}
	}
}

func TestPathSeparatorTests(test *testing.T) {
	for _, text := range []string{"a/b", "a\\b", "/", "\\"} {
		if !hasSeparator(text) {
			test.Errorf("hasSeparator(%q) = false, want true", text)
		}
	}
	for _, text := range []string{"", "a.b", "a-b"} {
		if hasSeparator(text) {
			test.Errorf("hasSeparator(%q) = true, want false", text)
		}
	}
}

func TestParentSegmentMatchesOnlyWholeSegments(test *testing.T) {
	for text, want := range map[string]bool{
		"..": true, "../x": true, "x/..": true, "x/../y": true, "x\\..\\y": true,
		"..x": false, "x..": false, "a..b": false, ".": false, "x/..y": false,
	} {
		if got := parentSegment.Test(text); got != want {
			test.Errorf("parentSegment.Test(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestDirectorySegmentKeepsWordCharactersDotsAndDashes(test *testing.T) {
	for text, want := range map[string]bool{
		"a-b_c.txt": true, "..": true, ".": true, "": false, "a/b": false, "a b": false, "a\n": false, "é": false,
	} {
		if got := directorySegment.Test(text); got != want {
			test.Errorf("directorySegment.Test(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestNodeAtAndIndexOfNodeMatchJavaScriptIndexing(test *testing.T) {
	file := parse("a; b; c;")
	statements := file.Statements.Nodes
	if nodeAt(statements, -1) != nil || nodeAt(statements, 3) != nil || nodeAt(statements, 1) != statements[1] {
		test.Error("nodeAt must answer nil outside the list")
	}
	if indexOfNode(statements, statements[2]) != 2 || indexOfNode(statements, file.AsNode()) != -1 {
		test.Error("indexOfNode must answer -1 for a missing node")
	}
}
