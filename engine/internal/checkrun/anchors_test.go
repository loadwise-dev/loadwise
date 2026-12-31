package checkrun

import (
	"slices"
	"testing"
)

// The expected line is the normalized line a saved baseline holds.
func TestAnchorsSplitJsxClosingTagAsNodeDoes(t *testing.T) {
	file := "/project/title.tsx"
	text := "const title = <h1>Loadwise</h1>;\n"
	anchors := Anchors([]Location{{File: file, Line: 1}}, map[string]string{file: text}, false)
	want := baselineTokensPrefix + `[true,["const","title","=","<","h1",">","Loadwise","<","/","h1",">"]]`
	if got := anchors[0].StatementLine; got == nil || *got != want {
		t.Fatalf("statement line = %v, want %q", got, want)
	}
}

func TestTheFirstOccurrenceOfARepeatedLocationKeepsItsNormalizedLine(t *testing.T) {
	const file = "/virtual/orders.ts"
	column := 3
	location := Location{File: file, Line: 2, Column: &column}
	anchors := Anchors([]Location{location, {File: file}, location},
		map[string]string{file: "function orders() {\n  refresh();\n}"}, false)
	first, skipped, repeated := anchors[0], anchors[1], anchors[2]
	if first.ContextFingerprint == nil || repeated.ContextFingerprint == nil || skipped.ContextFingerprint != nil {
		t.Fatalf("got %+v", anchors)
	}
	if first.StatementLine == nil || !slices.Equal(first.DeclarationPath, []string{"orders"}) ||
		*first.ContextFingerprint != *repeated.ContextFingerprint {
		t.Errorf("got %+v and %+v", first, repeated)
	}
}
