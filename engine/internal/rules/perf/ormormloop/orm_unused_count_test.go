package ormormloop

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestCountDestructuringKeys(t *testing.T) {
	for _, example := range []struct {
		method, binding string
		want            bool
	}{
		{"findAndCountAll", "{ rows: records }", true},
		{"findAndCountAll", "{ 'rows': records }", true},
		{"findAndCountAll", "{ ['rows']: records }", true},
		{"page", "{ ['results']: records }", true},
		{"range", "{ ['total']: records }", false},
		{"findAndCountAll", "{ [key]: records }", false},
		{"findAndCountAll", "{ rows, ...rest }", false},
		{"findAndCountAll", "{ rows, count }", false},
		{"findAndCount", "[records,,]", true},
		{"findAndCount", "[, count]", false},
		{"findAndCount", "[records, count]", false},
		{"findAndCount", "[records, ...args]", false},
		{"findAndCount", "[...records]", false},
	} {
		const filename = "/count.ts"
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: filename, Path: filename}, "const "+example.binding+" = result;", core.ScriptKindTS)
		declarations := file.Statements.Nodes[0].AsVariableStatement().DeclarationList.AsVariableDeclarationList()
		pattern := declarations.Declarations.Nodes[0].Name()
		if got := keepsOnlyRows(pattern, countingMethods[example.method].rowsSlot); got != example.want {
			t.Errorf("%s %s keeps only rows = %v, want %v", example.method, example.binding, got, example.want)
		}
	}
}
