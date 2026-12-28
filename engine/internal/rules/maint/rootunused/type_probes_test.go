package rootunused

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestUnusedTypeProbes(t *testing.T) {
	const probes = `function testDirect() {
  api.send("valid");
  // @ts-expect-error numbers are invalid
  api.send(123);
}
function testBoth() {
  api.send("valid");
  api("valid");
}
function testErrors() {
  // @ts-expect-error no object form
  api({});
}
function testUnrelated() {
  cleanup();
}
export {};`
	for _, sample := range []struct {
		name       string
		source     string
		kind       core.ScriptKind
		contextual int
	}{
		{"negative and positive probes", probes, core.ScriptKindTS, 3},
		{"unpaired directives", strings.NewReplacer("api.send(123)", "ignored(123)", "api({})", "skipped({})").Replace(probes), core.ScriptKindTS, 0},
		{"declaration export", strings.ReplaceAll(probes, "export {};", "export const live = true;"), core.ScriptKindTS, 0},
		{"runtime entry", probes + "\nstart();", core.ScriptKindTS, 0},
		{"public module", probes + "\nexport const version = 1;", core.ScriptKindTS, 0},
		{"ignore directives", strings.ReplaceAll(probes, "@ts-expect-error", "@ts-ignore"), core.ScriptKindTS, 0},
		{"directive lookalikes", strings.ReplaceAll(probes, "// @ts-expect-error", "// explains @ts-expect-error"), core.ScriptKindTS, 0},
		{"ordinary helpers", strings.ReplaceAll(probes, "function test", "function handle"), core.ScriptKindTS, 0},
		{"ambient declaration", "declare function testPlatform(): void;\n" + probes, core.ScriptKindTS, 0},
		{"overload", "function testOverload(): void;\nfunction testOverload() {}\n" + probes, core.ScriptKindTS, 0},
		{"javascript", probes, core.ScriptKindJS, 0},
	} {
		t.Run(sample.name, func(t *testing.T) {
			const file = "/project/src/examples.ts"
			source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: file, Path: file}, sample.source, sample.kind)
			findings := CheckUnusedBindings(source, "src/examples.ts", nil)
			if len(findings) != 4 {
				t.Fatalf("got %d findings, want four private functions", len(findings))
			}
			for index, finding := range findings {
				contextual := finding.String("contextualReason") != ""
				if finding.RuleID() != "unused-local-function" || contextual != (index < sample.contextual) {
					t.Errorf("line %d: %s, contextual = %v", finding.Line(), finding.RuleID(), contextual)
				}
			}
		})
	}
}
