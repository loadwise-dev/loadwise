package rootunused

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestUnusedCompileCheckFunctions(t *testing.T) {
	for _, sample := range []struct {
		name, comment, body string
		contextual          bool
	}{
		{"said to be never invoked", "// Never invoked: compile-time guarantees.", "client.get({id: 1});\n// @ts-expect-error id is required\nclient.get({});", true},
		{"types only", "", "type Checked = Assert<Exact<Left, Right>>;", true},
		{"an ordinary generic type", "", "type Row = Partial<Options>;", false},
		{"only a declaration", "", "interface Options { id: number }", false},
		{"said to be a leftover", "// Never called since version 3.", "// @ts-expect-error no types\nwindow.widget.init();", false},
		{"no comment", "", "client.get({id: 1});\n// @ts-expect-error id is required\nclient.get({});", false},
		{"other comment", "// Loads the widget.", "// @ts-expect-error no types\nwindow.widget.init();", false},
		{"a comment about checking data", "// Type checks the payload before it is sent.", "// @ts-expect-error old signature\nclient.send({});", false},
		{"compile-time as a subject", "// Registers the compile-time plugins.", "// @ts-expect-error no types\nbundler.register({});", false},
		{"only type checked", "// Never called, only type checked.", "// @ts-expect-error id is required\nclient.get({});", true},
		{"work beside the checks", "// Compile-time checks.", "// @ts-expect-error old signature\nclient.get({});\nif (ready) start();", false},
		{"no expected error", "// Compile-time checks.", "client.get({id: 1});\nclient.get({});", false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			const file = "/project/src/contract.ts"
			text := "export const live = 1;\n" + sample.comment + "\nfunction typedQueries() {\n" + sample.body + "\n}"
			source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: file, Path: file}, text, core.ScriptKindTS)
			findings := CheckUnusedBindings(source, "src/contract.ts", nil)
			if len(findings) != 1 || (findings[0].String("contextualReason") != "") != sample.contextual {
				t.Errorf("got %v, want one finding with contextual=%v", findings, sample.contextual)
			}
		})
	}
}
