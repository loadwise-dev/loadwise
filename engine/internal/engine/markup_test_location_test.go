package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// A minified page among the tests is noted like an unparsed test script, but is no gap in the coverage.
func TestMinifiedMarkupInTestLocationsIsNotListed(t *testing.T) {
	minified := strings.Repeat("<p>text</p>", 1000)
	files := []string{"/site/public/page.html", "/site/tests/fixtures/page.html"}
	sources := map[string]string{files[0]: minified, files[1]: minified}
	shared := newScanFS(vfstest.FromMap(sources, true))
	scan := &rule.Scan{CurrentDirectory: "/site", FS: shared, SharesDiskAnswers: true}
	shared.scan = scan
	program := &rule.Program{Scan: scan, FS: shared}
	run := &KindRun{Scan: scan, FS: &kindFS{scanFS: shared, program: program}, Program: program}
	payload, _ := json.Marshal(markupInput{Mode: markupA11y, Files: files})
	answer, err := runMarkup(run, payload)
	if err != nil {
		t.Fatal(err)
	}
	result, notes := answer.(markupResult), program.TakeNotes()
	if len(result.SkippedFiles) != 1 || result.SkippedFiles[0].File != "public/page.html" || result.ScannedFiles != 0 {
		t.Errorf("%d scanned, skipped %v", result.ScannedFiles, result.SkippedFiles)
	}
	if len(notes) != 2 || !strings.Contains(notes[1], "tests/fixtures/page.html") {
		t.Errorf("notes %q", notes)
	}
}
