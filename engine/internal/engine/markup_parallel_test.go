package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// Files are read together; findings, notes and skipped files keep the order of the request.
func TestMarkupFilesAreReportedInOrder(t *testing.T) {
	sources, names := map[string]string{}, []string{}
	for number := range 60 {
		name := fmt.Sprintf("/site/%02d.html", number)
		sources[name] = `<img src="a.png">`
		if number%3 == 0 {
			sources[name] = strings.Repeat("<p>text</p>", 1000)
		}
		names = append(names, name)
	}
	shared := newScanFS(vfstest.FromMap(sources, true))
	scan := &rule.Scan{CurrentDirectory: "/site", FS: shared, SharesDiskAnswers: true}
	shared.scan = scan
	program := &rule.Program{Scan: scan, FS: shared}
	run := &KindRun{Scan: scan, FS: &kindFS{scanFS: shared, program: program}, Program: program}
	payload, _ := json.Marshal(markupInput{Mode: markupA11y, Files: names})
	answer, err := runMarkup(run, payload)
	if err != nil {
		t.Fatal(err)
	}
	result, notes := answer.(markupResult), program.TakeNotes()
	if len(result.Findings) != 40 || len(result.SkippedFiles) != 20 || len(notes) != 20 || result.ScannedFiles != 40 {
		t.Fatalf("%d findings, %d skipped, %d notes, %d scanned", len(result.Findings), len(result.SkippedFiles), len(notes), result.ScannedFiles)
	}
	for index, skipped := range result.SkippedFiles {
		if want := fmt.Sprintf("%02d.html", 3*index); skipped.File != want || !strings.Contains(notes[index], want) {
			t.Errorf("skipped file %d is %s with note %q, want %s", index, skipped.File, notes[index], want)
		}
	}
	previous := ""
	for _, finding := range result.Findings {
		if finding.File() <= previous {
			t.Errorf("%s follows %s", finding.File(), previous)
		}
		previous = finding.File()
	}
}
