package checkrun

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestFixNotesComeInFileOrder(t *testing.T) {
	options := &fixOptions{byFile: map[string]*fileOptions{
		"/p/c.ts": {notes: []string{"Note: base two"}},
		"/p/a.ts": {notes: []string{"Note: base one", "Note: base two"}},
		"/p/b.ts": {},
	}}
	want := []string{"Note: base one", "Note: base two", "Note: base two"}
	if notes := options.notes(); !slices.Equal(notes, want) {
		t.Errorf("notes %q, want %q", notes, want)
	}
}

func TestContextualExportsStayOutOfASharedEditOfEveryFix(t *testing.T) {
	plain := jsv.NewObject(jsv.Member{Key: "id", Value: "plain"})
	reviewed := jsv.NewObject(jsv.Member{Key: "id", Value: "reviewed"}, jsv.Member{Key: "contextualReason", Value: "Reviewed"})
	findings := []*jsv.Object{plain, reviewed}
	if shared := sharable(findings, fixSelection{requested: true, all: true}); len(shared) != 1 || shared[0] != plain {
		t.Fatalf("all: %v", shared)
	}
	if shared := sharable(findings, fixSelection{requested: true, ids: map[string]bool{"reviewed": true}}); len(shared) != 2 {
		t.Fatalf("chosen ids: %v", shared)
	}
	if findings[1] != reviewed {
		t.Fatal("the report's findings changed")
	}
}
