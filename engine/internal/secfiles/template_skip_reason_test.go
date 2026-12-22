package secfiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A case of test/security/template-javascript-url.test.ts.
func TestAnUnreadableComponentNamesEachEnabledTemplateCheck(t *testing.T) {
	for _, test := range []struct {
		markup, urls bool
		want         string
	}{
		{true, true, "raw HTML template analysis and template URL binding analysis"},
		{true, false, "raw HTML template analysis"},
		{false, true, "template URL binding analysis"},
	} {
		enabled := func(on bool) func(string) bool { return func(string) bool { return on } }
		s := &scanner{options: Options{ShouldCheckMarkup: enabled(test.markup), ShouldCheckUrlBindings: enabled(test.urls)}}
		if got := templateAnalysisNames[s.templateChecksFor("/app/Locked.vue").readCheck]; got != test.want {
			t.Errorf("markup %v, urls %v: %q", test.markup, test.urls, got)
		}
	}
}

// A case of test/security/template-server-raw.test.ts.
func TestAnOversizedServerTemplateIsSkippedWithATemplateNote(t *testing.T) {
	file := filepath.Join(t.TempDir(), "page.ejs")
	if err := os.WriteFile(file, []byte(strings.Repeat("a", maxFileBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	var notes []string
	_, read := readScannedFile(filepath.ToSlash(file), func(note string) { notes = append(notes, note) }, "raw")
	if read || len(notes) != 1 || notes[0] != "Template exceeds the 1 MiB analysis limit." {
		t.Errorf("read %v, notes %q", read, notes)
	}
}
