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

func TestForwardTestMethodArguments(t *testing.T) {
	const file = "tests/browser/cases.mjs"
	const wrapper = "instance.open = function () { return original.apply(instance, arguments); };"
	for _, sample := range []struct {
		file, code string
		want       int
	}{
		{file, wrapper, 0},
		{"src/client.mjs", wrapper, 1},
		{file, "instance.open = function () { return original.apply(other, arguments); };", 1},
		{file, "instance.open = function () { inspect(arguments[0]); return original.apply(instance, arguments); };", 1},
		{file, "function run() { return original.apply(instance, arguments); }", 1},
	} {
		path := "/p/" + sample.file
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: path, Path: tspath.Path(path)}, sample.code, core.ScriptKindJS)
		got := 0
		for _, finding := range checkModernSyntax(source, sample.file, nil) {
			if finding.RuleID() == "arguments-object" {
				got++
			}
		}
		if got != sample.want {
			t.Errorf("%s %s: got %d findings, want %d", sample.file, sample.code, got, sample.want)
		}
	}
}

func TestCompatibilityShimArguments(t *testing.T) {
	const header = "// Compatibility shims from an upstream library\n"
	const forwarding = "return await handler(...arguments);"
	for _, sample := range []struct {
		prefix, body string
		want         int
	}{
		{header, forwarding, 0},
		{"", forwarding, 1},
		{"const text = 'compatibility shim'; ", forwarding, 1},
		{header, forwarding + " inspect(arguments[0]);", 1},
		{header, "return handler(prefix, ...arguments);", 1},
		{header, "debug(...arguments);", 1},
		{header, "return handler(arguments);", 1},
	} {
		text := sample.prefix + "function wrap(handler) { return async function () { " + sample.body + " } }"
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/a.mjs", Path: tspath.Path("/p/a.mjs")}, text, core.ScriptKindJS)
		got := 0
		for _, finding := range checkModernSyntax(source, "a.mjs", nil) {
			if finding.RuleID() == "arguments-object" {
				got++
			}
		}
		if got != sample.want {
			t.Errorf("%q: got %d findings, want %d", text, got, sample.want)
		}
	}
}
