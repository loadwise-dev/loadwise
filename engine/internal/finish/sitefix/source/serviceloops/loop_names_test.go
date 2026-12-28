package serviceloops

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

// An edit must not reuse any name the loop binds, however deeply it is destructured.
func TestLoopNamesCoverNestedBindingsDefaultsRestAndHoles(t *testing.T) {
	const source = `for (const [first, , { nested: [value = 1, ...remaining] }] of records) {
  const { key: renamed, options: { ready = false }, ...properties } = first;
  const [, last] = remaining;
}`
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/bindings.ts", Path: "/bindings.ts"}, source, core.ScriptKindTS)
	loop := file.Statements.Nodes[0].AsForInOrOfStatement()
	binding := loop.Initializer.AsVariableDeclarationList().Declarations.Nodes[0].Name()
	got := loopNames(binding, loop.Statement).Values()
	want := []string{"first", "value", "remaining", "renamed", "ready", "properties", "last"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
