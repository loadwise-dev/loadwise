package architecturequalitydata

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestAccessorsCannotDeclareRestParameters(t *testing.T) {
	for code, want := range map[string]int{
		"export const shell = { get send() { return deliver.apply(this, arguments); } };":      0,
		"export const shell = { set send(value) { deliver(arguments); } };":                    0,
		"export const shell = { send() { deliver(arguments); } };":                             1,
		"export const shell = { get send() { return function () { deliver(arguments); }; } };": 1,
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/a.ts", Path: tspath.Path("/p/a.ts")}, code, core.ScriptKindTS)
		count := 0
		for _, finding := range checkModernSyntax(source, "a.ts", nil) {
			if finding.RuleID() == "arguments-object" {
				count++
			}
		}
		if count != want {
			t.Errorf("%q: got %d findings, want %d", code, count, want)
		}
	}
}
