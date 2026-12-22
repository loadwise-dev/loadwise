package architecturequalitydata

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestArgumentsOnlyForwardedThroughApplyIsNotReported(t *testing.T) {
	for _, testCase := range []struct {
		body string
		want int
	}{
		{"return callback.apply(this, arguments);", 0},
		{"return callback.apply(null, arguments);", 1},
		{"return callback(arguments);", 1},
		{"cache[arguments[0]] = 1; return callback.apply(this, arguments);", 1},
	} {
		text := "export function memoized() { " + testCase.body + " }"
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/a.ts", Path: tspath.Path("/p/a.ts")}, text, core.ScriptKindTS)
		got := 0
		for _, finding := range checkModernSyntax(source, "a.ts", nil) {
			if finding.RuleID() == "arguments-object" {
				got++
			}
		}
		if got != testCase.want {
			t.Errorf("%q: got %d findings, want %d", testCase.body, got, testCase.want)
		}
	}
}
