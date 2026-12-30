package template

import (
	"slices"
	"strings"
	"testing"
)

func TestWalkElementsPreservesTreeOrderAndOwnership(t *testing.T) {
	document := TemplateDocument("list.html", "<ul><li><b>One</b></li><li>Two</li></ul><p>End</p>", DialectHTML, nil)
	first := document.Roots[0]
	want := []*MarkupElement{first, first.Children[0], first.Children[0].Children[0], first.Children[1], document.Roots[1]}
	flat := WalkElements(document.Roots)
	if !slices.Equal(flat, want) {
		t.Fatalf("unexpected element order: got %v, want %v", flat, want)
	}
	clear(flat)
	if !slices.Equal(WalkElements(document.Roots), want) {
		t.Error("filtering a returned slice changed the tree")
	}
	if WalkElements(nil) != nil {
		t.Error("empty markup must retain a nil slice")
	}
}

func BenchmarkWalkElements(b *testing.B) {
	const articleCount = 1000
	document := TemplateDocument("list.html", strings.Repeat("<article><p>Text</p></article>", articleCount), DialectHTML, nil)
	b.ReportAllocs()
	for b.Loop() {
		WalkElements(document.Roots)
	}
}
