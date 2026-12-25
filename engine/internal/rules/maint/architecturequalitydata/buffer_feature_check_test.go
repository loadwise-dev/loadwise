package architecturequalitydata

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestBufferInMissingFactoryBranch(t *testing.T) {
	for _, test := range []struct {
		code string
		want int
	}{
		{"file.contents = typeof Buffer.from === 'function' ? Buffer.from(text) : new Buffer(text)", 0},
		{"const bytes = 'function' == typeof Buffer.alloc ? Buffer.alloc(8) : new Buffer(8)", 0},
		{"const bytes = typeof Buffer.from !== 'function' ? new Buffer(text) : Buffer.from(text)", 0},
		{"const bytes = Buffer.from ? Buffer.from(text) : new Buffer(text)", 0},
		{"const bytes = !Buffer.from ? new Buffer(text) : Buffer.from(text)", 0},
		{"if (Buffer.allocUnsafe) { use(Buffer.allocUnsafe(8)) } else { use(new Buffer(8)) }", 0},
		{"if (!Buffer.from) { exports.copy = function (text) { return new Buffer(text) } }", 0},
		{"const bytes = typeof Buffer.from === 'function' ? new Buffer(text) : Buffer.from(text)", 1},
		{"const bytes = typeof Buffer.isBuffer === 'function' ? Buffer.from(text) : new Buffer(text)", 1},
		{"const bytes = typeof Buffer.from === 'object' ? Buffer.from(text) : new Buffer(text)", 1},
		{"const bytes = Buffer.from && legacy ? Buffer.from(text) : new Buffer(text)", 1},
		{"if (Buffer.from) { use(new Buffer(text)) }", 1},
		{"const bytes = useNew ? Buffer.from(text) : new Buffer(text)", 1},
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/app.js", Path: tspath.Path("/p/app.js")}, test.code, core.ScriptKindJS)
		if got := len(CheckDeprecatedApis(source, "app.js")); got != test.want {
			t.Errorf("%s: got %d Buffer findings, want %d", test.code, got, test.want)
		}
	}
}
