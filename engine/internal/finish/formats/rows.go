package formats

import (
	"errors"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// skippedFileNote is one skipped file of a report, or a count of skipped files without a name.
type skippedFileNote struct {
	file   jsv.Value
	reason jsv.Value
}

// skippedFileNotes reads a report's skippedFiles: a list of {file, reason} or a count.
func skippedFileNotes(skipped jsv.Value) []skippedFileNote {
	if count, ok := skipped.(float64); ok {
		if count > 0 {
			plural := "s"
			if count == 1 {
				plural = ""
			}
			return []skippedFileNote{{file: jsv.Undefined, reason: "Skipped " + jskit.NumberToString(count) + " file" + plural + "."}}
		}
		return nil
	}
	items, _ := skipped.([]any)
	notes := make([]skippedFileNote, len(items))
	for index, item := range items {
		if jsv.Nullish(item) {
			throw(errors.New("TypeError: Cannot destructure a skipped file that is null or undefined"))
		}
		note := skippedFileNote{file: jsv.Undefined, reason: jsv.Undefined}
		if skippedFile, ok := record(item); ok {
			note.file, note.reason = skippedFile.Get("file"), skippedFile.Get("reason")
		}
		notes[index] = note
	}
	return notes
}

func (e Entry) skippedFileNotes() []skippedFileNote {
	if e.Report == nil {
		return nil
	}
	return skippedFileNotes(e.Report.Get("skippedFiles"))
}

// escapeMarkup escapes text for XML and HTML text and attributes; characters XML 1.0 excludes become U+FFFD.
func escapeMarkup(text string) string {
	var out strings.Builder
	out.Grow(len(text))
	for _, character := range text {
		switch {
		case character <= 0x08, character == 0x0B, character == 0x0C, character >= 0x0E && character <= 0x1F,
			character >= 0xD800 && character <= 0xDFFF, character == 0xFFFE, character == 0xFFFF:
			out.WriteRune('\uFFFD')
		case character == '&':
			out.WriteString("&amp;")
		case character == '<':
			out.WriteString("&lt;")
		case character == '>':
			out.WriteString("&gt;")
		case character == '"':
			out.WriteString("&quot;")
		case character == '\'':
			out.WriteString("&apos;")
		default:
			out.WriteRune(character)
		}
	}
	return out.String()
}

// reportRow is one finding with its repository-relative file ("" when it has none) and level.
type reportRow struct {
	finding *jsv.Object
	file    string
	level   string
	pillar  string
}

func (r *renderer) reportRows(entry Entry) []reportRow {
	repository := r.repositoryPathFor(entry.Root, entry.RepositoryDirectory)
	findings := entry.findings()
	rows := make([]reportRow, len(findings))
	for index, finding := range findings {
		file, _ := repository.filePath(finding.Get("file"))
		rows[index] = reportRow{finding: finding, file: file, level: r.findingLevel(entry.Pillar, finding), pillar: entry.Pillar}
	}
	return rows
}

// incompleteReason explains an incomplete checker run.
func (r *renderer) incompleteReason(entry Entry) string {
	coverage := entry.Coverage
	if exitCode := coverage.Get("exitCode"); !jsv.IsUndefined(exitCode) {
		return "Incomplete checker run (exit " + jsString(exitCode) + ")."
	}
	reason := coverage.Get("reason")
	description, ok := r.tables.IncompleteReasonText[jsString(reason)]
	if !ok {
		description = jsString(reason)
	}
	if entry.Report != nil {
		return "Some JavaScript or TypeScript files were not checked: " + description + "."
	}
	return "Checker report unavailable: " + description + "."
}

// coverageNote is a gap in a checker's coverage; notApplicable marks a checker that does not apply to the project.
type coverageNote struct {
	pillar        string
	reason        jsv.Value
	file          string
	notApplicable bool
}

func (r *renderer) coverageNotes(entry Entry) []coverageNote {
	var notes []coverageNote
	switch {
	case entry.coverageStatus() == "not-applicable":
		notes = append(notes, coverageNote{pillar: entry.Pillar, reason: "Not applicable. " + jsString(entry.Coverage.Get("reason")), notApplicable: true})
	case entry.coverageStatus() == "incomplete":
		notes = append(notes, coverageNote{pillar: entry.Pillar, reason: r.incompleteReason(entry)})
	case entry.Report == nil:
		notes = append(notes, coverageNote{pillar: entry.Pillar, reason: "Checker report unavailable."})
	}
	repository := r.repositoryPathFor(entry.Root, entry.RepositoryDirectory)
	for _, skipped := range entry.skippedFileNotes() {
		location, _ := repository.filePath(skipped.file)
		notes = append(notes, coverageNote{pillar: entry.Pillar, reason: skipped.reason, file: location})
	}
	return notes
}
