package checkrun

import "testing"

// The expected line is what normalizedBaselineLines of lib/shared/reporting/baseline-lines.ts answers.
func TestAnchorsSplitJsxClosingTagAsNodeDoes(t *testing.T) {
	file := "/project/title.tsx"
	text := "const title = <h1>Loadwise</h1>;\n"
	anchors := Anchors([]Location{{File: file, Line: 1}}, map[string]string{file: text}, false)
	want := baselineTokensPrefix + `[true,["const","title","=","<","h1",">","Loadwise","<","/","h1",">"]]`
	if got := anchors[0].StatementLine; got == nil || *got != want {
		t.Fatalf("statement line = %v, want %q", got, want)
	}
}
