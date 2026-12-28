package rootunused

import (
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestCalledInComments(t *testing.T) {
	for text, want := range map[string]bool{
		"/* it('x', () => {\n  open(panel);\n}); */":         true,
		"/*\n * const rows = await open(panel);\n */":        true,
		"const view = <div>\n{/* {open(panel)} */}\n</div>;": true,
		"// open(panel);":                                          false,
		"/* We used to open(panel) here. */":                       false,
		"/* db.open(file); */":                                     false,
		"const glob = 'src/**/*.ts';\nconst label = 'open(x)'":     false,
		"const label = `a /* ${1} open(panel)`;":                   false,
		"/* reopen(panel); */":                                     false,
		"/*\n * Panel helpers\n *\n * open(panel) - shows it\n */": false,
		"/*\n * open(panel)\n */":                                  false,
		"/* old helper (open() did this) */":                       false,
		"/* returnopen(1); */":                                     false,
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/a.tsx", Path: tspath.Path("/p/a.tsx")}, text, core.ScriptKindTSX)
		if got := calledInComments(blockComments(source), "open"); got != want {
			t.Errorf("%q: got %v, want %v", text, got, want)
		}
	}
}

func TestCallsOfALongCommentLineAreReadQuickly(t *testing.T) {
	comment := "/* " + strings.Repeat("see open(it) ", 70_000) + strings.Repeat(" ", 100_000) + "*/"
	started := time.Now()
	if calledInComments([]string{comment}, "open") {
		t.Error("prose was read as a call")
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Errorf("70000 matches on one line took %v", elapsed)
	}
}
