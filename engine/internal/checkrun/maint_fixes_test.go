package checkrun

import (
	"slices"
	"testing"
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
