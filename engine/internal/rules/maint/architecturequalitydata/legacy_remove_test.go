package architecturequalitydata

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestLegacyRecursiveRemove(t *testing.T) {
	const remove = "files.rmSync(path, {recursive:true});"
	const old = "files.rmdirSync(path, {recursive:true});"
	for _, test := range []struct {
		body string
		want int
	}{
		{"if (files.rm) {" + remove + "return;}" + old, 0},
		{"if (files.rmSync) {" + remove + "return;}" + old, 0},
		{"if (files.rm) {" + remove + "}" + old, 1},
		{"if (other.rm) {" + remove + "return;}" + old, 1},
		{"if (files.rm) {other.rmSync(path, {recursive:true});return;}" + old, 1},
		{"if (files.rm) {files.rmSync(another, {recursive:true});return;}" + old, 1},
		{"if (files.rm) {return;}" + old, 1},
		{old, 1},
	} {
		text := "const files = require('fs'); function clean(path) {" + test.body + "}"
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/a.ts", Path: tspath.Path("/p/a.ts")}, text, core.ScriptKindTS)
		if got := len(CheckDeprecatedApis(source, "a.ts")); got != test.want {
			t.Errorf("%s: got %d findings, want %d", test.body, got, test.want)
		}
	}
}
