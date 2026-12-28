package corejsonworking

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestProvesSkipRejectsAHoleForTheSetter(t *testing.T) {
	binding := holeDeclaration("const [loading, , extra] = useState(true)").Name().Elements()[0]
	if provesSkip(binding, "loading", ast.KindExclamationToken, nil) {
		t.Error("state without a setter proves nothing")
	}
}

// holeDeclaration parses source and returns its first variable declaration.
func holeDeclaration(source string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/a.ts", Path: "/a.ts"}, source, core.ScriptKindTS)
	statement := file.Statements.Nodes[0].AsVariableStatement()
	return statement.DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
}
