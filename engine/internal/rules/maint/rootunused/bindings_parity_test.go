package rootunused

import (
	"os"
	"testing"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/internal/parser"
	"github.com/microsoft/typescript-go/internal/tspath"
)

// expectedBindingFindings were produced by dist/bin/loadwise.js maint --json --all-findings on the sources in testdata.
type bindingFinding struct {
	file    string
	line    int
	column  int
	ruleID  string
	message string
}

var expectedBindingFindings = []bindingFinding{
	{"src/scopes.tsx", 1, 17, "unused-import", "'Fragment' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 1, 27, "unused-import", "'useState' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 2, 10, "unused-import", "'A' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 2, 13, "unused-import", "'B' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 2, 19, "unused-import", "'D' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 2, 22, "unused-import", "'E' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 2, 28, "unused-import", "'G' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 2, 31, "unused-import", "'H' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 2, 34, "unused-import", "'I' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 2, 37, "unused-import", "'J' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 2, 43, "unused-import", "'L' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 3, 15, "unused-import", "'M' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 4, 8, "unused-import", "'def' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 6, 10, "unused-import", "'Tpl' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 6, 15, "unused-import", "'Cond' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 21, 7, "unused-local-variable", "'fnExpr' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."},
	{"src/scopes.tsx", 22, 7, "unused-local-variable", "'tag' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."},
	{"src/scopes.tsx", 23, 10, "unused-local-function", "'Unused2' is a local function with no references. Remove the declaration if it is not needed."},
	{"src/js.js", 5, 7, "unused-local-variable", "'dead' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."},
	{"src/main.ts", 2, 8, "unused-import", "'fs' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/main.ts", 2, 14, "unused-import", "'readFile' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/main.ts", 2, 24, "unused-import", "'wf' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/main.ts", 3, 8, "unused-import", "'ns' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/main.ts", 4, 15, "unused-import", "'Foo' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/main.ts", 8, 7, "unused-local-variable", "'unusedLocal' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."},
	{"src/main.ts", 11, 7, "unused-local-variable", "'é' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."},
	{"src/main.ts", 13, 10, "unused-local-function", "'unusedFn' is a local function with no references. Remove the declaration if it is not needed."},
	{"src/main.ts", 17, 9, "unused-local-variable", "'inner' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."},
	{"src/main.ts", 18, 12, "unused-local-function", "'innerFn' is a local function with no references. Remove the declaration if it is not needed."},
	{"src/main.ts", 22, 21, "unused-local-variable", "'deadEmoji' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."},
	{"src/main.ts", 23, 7, "unused-local-variable", "'onlyEmoji' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."},
	{"src/main.ts", 23, 33, "unused-local-variable", "'deadAfter' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."},
}

func parseTestdata(t *testing.T, name string, kind core.ScriptKind) *ast.SourceFile {
	t.Helper()
	text, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	fileName := "/project/src/" + name
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: tspath.Path(fileName)}, string(text), kind)
}

func TestCheckUnusedBindingsMatchesTheTypeScript(t *testing.T) {
	sources := map[string]core.ScriptKind{"main.ts": core.ScriptKindTS, "js.js": core.ScriptKindJS, "scopes.tsx": core.ScriptKindTSX}
	for name, kind := range sources {
		sourceFile := parseTestdata(t, name, kind)
		file := "src/" + name
		got := []bindingFinding{}
		for _, finding := range CheckUnusedBindings(sourceFile, file, nil) {
			got = append(got, bindingFinding{finding.File(), finding.Line(), finding.Column(), finding.RuleID(), finding.String("message")})
		}
		want := []bindingFinding{}
		for _, expected := range expectedBindingFindings {
			if expected.file == file {
				want = append(want, expected)
			}
		}
		// The TypeScript report sorts by position; the function returns imports, then variables, then functions.
		if len(got) != len(want) {
			t.Fatalf("%s: %d findings, want %d: %v", name, len(got), len(want), got)
		}
		for _, expected := range want {
			found := false
			for _, finding := range got {
				if finding == expected {
					found = true
				}
			}
			if !found {
				t.Errorf("%s: missing %v in %v", name, expected, got)
			}
		}
	}
}
