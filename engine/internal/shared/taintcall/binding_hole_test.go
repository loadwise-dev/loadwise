package taintcall

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestBindsNameSkipsArrayHoles(t *testing.T) {
	pattern := holeDeclaration("const [, second] = rows").Name()
	if !bindsName(pattern, "second") || bindsName(pattern, "first") {
		t.Error("a pattern with a hole binds exactly its named elements")
	}
}

// holeDeclaration parses source and returns its first variable declaration.
func holeDeclaration(source string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/a.ts", Path: "/a.ts"}, source, core.ScriptKindTS)
	statement := file.Statements.Nodes[0].AsVariableStatement()
	return statement.DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
}
