package architecturequalitydata

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestDeliberateArgumentsAreContextual(t *testing.T) {
	const queue = "window.track = function () { window.track.queue.push([].slice.call(arguments)); };"
	const script = " const loader = document.createElement('script'); document.head.append(loader);"
	for _, sample := range []struct {
		code       string
		findings   int
		contextual bool
	}{
		{"function send(...values) { deliver(arguments); }", 1, true},
		{"function send() { deliver(arguments); }", 1, false},
		{queue + script, 1, true},
		{queue, 1, false},
		{"function send() { deliver(arguments); }" + script, 1, false},
		{"function send() {\n// oxlint-disable-next-line prefer-rest-params\ndeliver(arguments); }", 0, false},
		{"function send() {\n// oxlint-disable-next-line no-console\ndeliver(arguments); }", 1, false},
	} {
		text := "export {};\n" + sample.code
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/a.ts", Path: tspath.Path("/p/a.ts")}, text, core.ScriptKindTS)
		count := 0
		for _, finding := range checkModernSyntax(source, "a.ts", nil) {
			if finding.RuleID() != "arguments-object" {
				continue
			}
			count++
			if reason := finding.String("contextualReason"); (reason != "") != sample.contextual {
				t.Errorf("%q: reason = %q, want contextual = %v", sample.code, reason, sample.contextual)
			}
		}
		if count != sample.findings {
			t.Errorf("%q: got %d findings, want %d", sample.code, count, sample.findings)
		}
	}
}
