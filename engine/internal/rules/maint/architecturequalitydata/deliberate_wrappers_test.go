package architecturequalitydata

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// Neither the shape of the function nor the name of a type proves that the older form is needed here.
func TestReplaceableArgumentsAndWrappersStayVisible(t *testing.T) {
	for _, sample := range []struct{ rule, code string }{
		{"arguments-object", "export const all = (requests) => $.when.apply($, requests).then(function () { return arguments; });"},
		{"arguments-object", "export function toList() { return arguments; }\nexport const list = Array.from(toList(1, 2));"},
		{"redundant-promise-wrapper", "export function adapt(work: DeferredPromise<string>) { return new Promise((resolve, reject) => { work.then(resolve, reject); }); }"},
		{"redundant-promise-wrapper", "export async function adapt(work: JQueryDeferred<string>) { return new Promise((resolve, reject) => { work.then(resolve, reject); }); }"},
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/a.ts", Path: tspath.Path("/p/a.ts")}, sample.code, core.ScriptKindTS)
		findings := checkModernSyntax(source, "a.ts", nil)
		if len(findings) != 1 || findings[0].RuleID() != sample.rule {
			t.Errorf("%q: got %v, want one %s", sample.code, findings, sample.rule)
			continue
		}
		if reason := findings[0].String("contextualReason"); reason != "" {
			t.Errorf("%q: hidden with %q", sample.code, reason)
		}
	}
}
