package architecturequalitydata

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestDocumentedPromiseAdapter(t *testing.T) {
	const explanation = "// The library returns non-native promises. Attach rejection handlers immediately\n// before await adopts the result.\n"
	const bridge = "function toNativePromise<T>(input: Promise<T>) { return new Promise((resolve, reject) => { input.then(resolve, reject) }); }"
	for _, testCase := range []struct {
		source string
		want   int
	}{
		{explanation + bridge, 0},
		{bridge, 1},
		{"// Returns a native promise.\n" + bridge, 1},
		{explanation + "function other() {}\n" + bridge, 1},
		{explanation + "function load(input) { return new Promise((ok, fail) => input.then(ok, fail)); }", 1},
		{explanation + "function toNativePromise(input) { return new Promise((ok, fail) => other.then(ok, fail)); }", 1},
		{explanation + "function toNativePromise(input) { return new Promise((ok, fail) => fetch(input).then(ok, fail)); }", 1},
		{explanation + "function toNativePromise(input) { return new Promise(ok => input.then(ok)); }", 1},
		{explanation + bridge + "\nconst extra = new Promise((ok, fail) => input.then(ok, fail));", 1},
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/a.ts", Path: tspath.Path("/p/a.ts")}, testCase.source, core.ScriptKindTS)
		got := 0
		for _, finding := range checkModernSyntax(source, "a.ts", nil) {
			if finding.RuleID() == "redundant-promise-wrapper" {
				got++
			}
		}
		if got != testCase.want {
			t.Errorf("%s: got %d wrappers, want %d", testCase.source, got, testCase.want)
		}
	}
}
