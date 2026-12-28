package source

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestCollectBindingNamesSkipsArrayHoles(t *testing.T) {
	names := collectBindingNames(holeDeclaration("const [, second, , [, fourth]] = rows").Name(), nil)
	if !slices.Equal(names, []string{"second", "fourth"}) {
		t.Errorf("names = %v", names)
	}
}

// holeDeclaration parses source and returns its first variable declaration.
func holeDeclaration(source string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/a.ts", Path: "/a.ts"}, source, core.ScriptKindTS)
	statement := file.Statements.Nodes[0].AsVariableStatement()
	return statement.DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
}
