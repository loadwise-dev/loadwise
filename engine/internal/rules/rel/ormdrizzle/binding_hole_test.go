package ormdrizzle

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestExistenceCheckRejectsAnArrayHole(t *testing.T) {
	statement := holeDeclaration("const [,] = await db.select()").Parent.Parent
	if _, ok := existenceCheck(statement); ok {
		t.Error("a hole binds no existing row")
	}
}

// holeDeclaration parses source and returns its first variable declaration.
func holeDeclaration(source string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/a.ts", Path: "/a.ts"}, source, core.ScriptKindTS)
	statement := file.Statements.Nodes[0].AsVariableStatement()
	return statement.DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
}
