package sitefix

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestInnermostNodeMatchesFullWalk(t *testing.T) {
	for name, text := range map[string]string{
		"a.tsx":     "// lead\nconst x = <><b>A</b><i>B</i></>; function f() { return x }",
		"a.js":      "const value = /** @type {number} */ (item); // trail",
		"broken.ts": "export const a = ; function f({x, y}) { return [x,y]; }",
	} {
		source := NewFile(name, "/"+name, text, nil).Source
		for offset := -1; offset <= len(text); offset++ {
			var expected *ast.Node
			var visit func(*ast.Node)
			visit = func(node *ast.Node) {
				if Start(source, node) <= offset && offset < node.End() {
					expected = node
					tsx.ForEachChild(node, visit)
				}
			}
			visit(source.AsNode())
			if InnermostNodeAt(source, offset) != expected {
				t.Fatalf("%s: wrong node at %d", name, offset)
			}
		}
	}
}

func TestManyEditsUseOneOutputBuffer(t *testing.T) {
	edits := make([]Edit, 128)
	for i := range edits {
		edits[i] = Edit{Start: i, End: i + 1, NewText: "y"}
	}
	text := strings.Repeat("x", len(edits))
	expected := strings.Repeat("y", len(edits))
	allocations := testing.AllocsPerRun(10, func() {
		if ApplyEdits(text, edits) != expected {
			t.Fatal("incorrect replacement")
		}
	})
	if allocations >= float64(len(edits)) {
		t.Fatalf("%.0f allocations for %d edits", allocations, len(edits))
	}
}

func TestEditOrderingAndBounds(t *testing.T) {
	for _, scenario := range []struct {
		edits []Edit
		want  string
	}{
		{[]Edit{{Start: 1, End: 2, NewText: "z"}, {Start: 1, End: 1, NewText: "p"}, {Start: 1, End: 1, NewText: "q"}}, "apqzc"},
		{[]Edit{{Start: 1, End: 3, NewText: "x"}, {Start: 2, End: 3, NewText: "yz"}}, "axz"},
		{[]Edit{{Start: 4, End: 4, NewText: "!"}, {Start: 5, End: 5, NewText: "?"}}, "abc?!"},
		{[]Edit{{Start: -1, End: 0, NewText: "!"}, {Start: 2, End: 1, NewText: "+"}}, "!ab+bc"},
	} {
		if got := ApplyEdits("abc", scenario.edits); got != scenario.want {
			t.Errorf("ApplyEdits(%v) = %q, want %q", scenario.edits, got, scenario.want)
		}
	}
}

func TestValidFixRejectsInvalidRangesBeforeRendering(t *testing.T) {
	file := NewFile("a.html", "/a.html", "abc", nil)
	for _, edits := range [][]Edit{
		{{Start: 2, End: 1, NewText: "+"}},
		{{Start: -1, End: 0}},
		{{Start: 1, End: 4}},
		{{Start: 1, End: 3}, {Start: 0, End: 2}},
		{{Start: 1, End: 1, NewText: "+"}, {Start: 0, End: 2}},
	} {
		if ValidFix(file, edits) {
			t.Errorf("accepted invalid edits %+v", edits)
		}
	}
	if !ValidFix(file, []Edit{{Start: 0, End: 2}, {Start: 0, End: 0, NewText: "+"}}) {
		t.Fatal("rejected an insertion at the start of a replacement")
	}
}

func TestHunksNormalizeInsertedLinesToFileEndings(t *testing.T) {
	for _, ending := range []string{"\n", "\r\n"} {
		file := NewFile("a.html", "/a.html", "one"+ending+"two", nil)
		edits := []Edit{{Start: 0, End: 3, NewText: "a\nb\r\nc"}}
		changes := Hunks(file, HunkEdits(edits), 0)
		if len(changes) != 1 || changes[0].Before != "one" || changes[0].After != "a"+ending+"b"+ending+"c" {
			t.Errorf("unexpected %q hunk %+v", ending, changes)
		}
	}
}

func TestHunksPreserveTheByteOrderMarkAcrossFirstLineEdits(t *testing.T) {
	file := NewFile("a.html", "/a.html", bom+"abc", nil)
	for _, scenario := range []struct {
		edit Edit
		want string
	}{
		{Edit{Start: 0, End: len(bom)}, bom + "abc"},
		{Edit{Start: 0, End: len(bom) + 1, NewText: "x"}, bom + "xbc"},
		{Edit{Start: 0, End: 0, NewText: "x"}, bom + "xabc"},
	} {
		changes := Hunks(file, HunkEdits([]Edit{scenario.edit}), 0)
		if len(changes) != 1 || changes[0].Before != file.Text || changes[0].After != scenario.want {
			t.Errorf("edit %+v produced %+v, want %q", scenario.edit, changes, scenario.want)
		}
	}
}
