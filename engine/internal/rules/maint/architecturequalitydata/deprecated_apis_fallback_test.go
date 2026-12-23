package architecturequalitydata

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestBufferFallbacks(t *testing.T) {
	for _, test := range []struct {
		code string
		want int
	}{
		{"exports.allocate = Buffer.alloc || function(size) { const bytes = Buffer(size); return bytes }", 0},
		{"exports.copy = Buffer.from || function(text, enc) { return enc ? Buffer(text, enc) : Buffer(text) }", 0},
		{"const copy = Buffer.from || (text => new Buffer(text))", 0},
		{"if (!Buffer.alloc && Buffer(5).slice(10).length < 0) fix()", 0},
		{"if (!Buffer.alloc && Buffer(5).slice(10).length < 0) fix(); Buffer(8)", 1},
		{"const copy = Other.from || (text => Buffer(text))", 1},
		{"const copy = Buffer.isBuffer || (text => Buffer(text))", 1},
		{"const copy = Buffer.from && (text => Buffer(text))", 1},
		{"const copy = Buffer.from || (text => Buffer(other))", 1},
		{"const copy = Buffer.from || (text => () => Buffer(text))", 1},
		{"const copy = Buffer.from || (text => Buffer(text)); Buffer(text)", 1},
		{"if (Buffer.alloc && Buffer(5).length) fix()", 1},
		{"if (!Other.alloc && Buffer(5).length) fix()", 1},
		{"if (!Buffer.from && Buffer(5).length) fix()", 1},
		{"if (!Buffer.alloc || Buffer(5).length) fix()", 1},
		{"if (!Buffer.alloc && Buffer('text').length) fix()", 1},
		{"if (!Buffer.alloc && (() => Buffer(5))) fix()", 1},
		{"if (!Buffer.alloc && process(Buffer(5))) fix()", 1},
		{"if (!Buffer.alloc && (bytes = Buffer(5))) fix()", 1},
		{"if (!Buffer.alloc && flag) Buffer(5)", 1},
		{"const alloc = Buffer.alloc || (size => Buffer(size, 'utf8'))", 1},
		{"const alloc = Buffer.alloc || make(Buffer(5))", 1},
		{"const alloc = Buffer.alloc || (() => Buffer(size))", 1},
		{"const alloc = Buffer.alloc || function (n) { return Buffer(n) }; const bad = new Buffer(6)", 1},
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/app.js", Path: tspath.Path("/p/app.js")}, test.code, core.ScriptKindJS)
		if got := len(CheckDeprecatedApis(source, "app.js")); got != test.want {
			t.Errorf("%s: got %d Buffer findings, want %d", test.code, got, test.want)
		}
	}
}
