package formats

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

var attributeBreaks = strings.NewReplacer("\n", "&#10;", "\r", "&#13;", "\t", "&#9;")

// attribute escapes text for an XML attribute value, keeping line breaks and tabs as character references.
func attribute(text string) string {
	return attributeBreaks.Replace(escapeMarkup(text))
}

// locatedRow is a report row placed on a file: a finding without a file in the repository goes on line 1 of the
// project's fallback file, as SARIF and the GitHub annotations do.
type locatedRow struct {
	reportRow
	line, column float64
}

func (r *renderer) locatedRows(entry Entry) []locatedRow {
	lookup := r.entryFindingFile(entry)
	findings := entry.findings()
	located := make([]locatedRow, 0, len(findings))
	for _, finding := range findings {
		file, ok := lookup.find(finding.Get("file"))
		if !ok {
			continue
		}
		row := reportRow{finding: finding, file: file.path, level: r.findingLevel(entry.Pillar, finding), pillar: entry.Pillar}
		line, column := 1.0, 1.0
		if !file.fallback {
			line, column = positivePosition(finding.Get("line")), positivePosition(finding.Get("column"))
		}
		located = append(located, locatedRow{reportRow: row, line: line, column: column})
	}
	return located
}

// locatedCoverage is each coverage gap placed on a file; a checker that does not apply is no gap.
func (r *renderer) locatedCoverage(entry Entry) []coverageNote {
	lookup := r.entryFindingFile(entry)
	var located []coverageNote
	for _, note := range r.coverageNotes(entry) {
		if note.notApplicable {
			continue
		}
		if note.file == "" {
			file, ok := lookup.find(jsv.Undefined)
			if !ok {
				continue
			}
			note.file = file.path
		}
		located = append(located, note)
	}
	return located
}

func sha256Hex(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func (r *renderer) gitlabCoverage(entry Entry) []any {
	var problems []any
	for _, note := range r.locatedCoverage(entry) {
		problems = append(problems, object(
			member("description", note.reason),
			member("check_name", r.tables.CoverageSource),
			member("fingerprint", sha256Hex(jsv.MustStringify([]any{note.pillar, note.file, r.tables.CoverageSource, note.reason}, 0))),
			member("severity", "info"),
			member("location", object(member("path", note.file), member("lines", object(member("begin", 1.0))))),
		))
	}
	return problems
}

func recordFirstColumn(columns map[string]float64, fingerprint string, column float64) {
	if first, known := columns[fingerprint]; !known || column < first {
		columns[fingerprint] = column
	}
}

func (r *renderer) formatGitlab(entries []Entry) string {
	type fallback struct {
		index  int
		column float64
	}
	var fallbacks []fallback
	firstColumn := map[string]float64{}
	problems := []any{}
	for _, entry := range entries {
		for _, row := range r.locatedRows(entry) {
			finding := row.finding
			fingerprint := finding.Get("id")
			if jsv.Nullish(fingerprint) {
				identity := []any{row.pillar, row.file, finding.Get("ruleId"), row.line, finding.Get("message")}
				legacy := sha256Hex(jsv.MustStringify(identity, 0))
				recordFirstColumn(firstColumn, legacy, row.column)
				fallbacks = append(fallbacks, fallback{index: len(problems), column: row.column})
				fingerprint = legacy
			}
			var severity jsv.Value
			switch impact := finding.Get("impactLevel"); {
			case row.level == "note":
				severity = "info"
			case jsv.Truthy(impact):
				severity = jsv.Undefined
				if mapped, ok := r.tables.GitlabSeverity[jsString(impact)]; ok {
					severity = mapped
				}
			case row.level == "error":
				severity = "major"
			default:
				severity = "minor"
			}
			problems = append(problems, object(
				member("description", finding.Get("message")),
				member("check_name", finding.Get("ruleId")),
				member("fingerprint", fingerprint),
				member("severity", severity),
				member("location", object(member("path", row.file), member("lines", object(member("begin", row.line))))),
			))
		}
	}
	// Keep the legacy fingerprint at the leftmost position regardless of report order.
	for _, row := range fallbacks {
		problem := problems[row.index].(*jsv.Object)
		legacy := problem.Str("fingerprint")
		if row.column > firstColumn[legacy] {
			problem.Set("fingerprint", sha256Hex(jsv.MustStringify([]any{legacy, row.column}, 0)))
		}
	}
	for _, entry := range entries {
		problems = append(problems, r.gitlabCoverage(entry)...)
	}
	return jsv.MustStringify(problems, 2)
}

const xmlDeclaration = `<?xml version="1.0" encoding="UTF-8"?>`

func (r *renderer) formatJunit(entries []Entry) string {
	caseCount, failureCount := 0, 0
	suites := make([]string, len(entries))
	for entryIndex, entry := range entries {
		rows := r.reportRows(entry)
		coverage := r.coverageNotes(entry)
		caseCount += len(rows) + len(coverage)
		failureCount += len(rows)
		cases := make([]string, 0, len(rows)+len(coverage))
		for index, row := range rows {
			file := row.file
			if file == "" {
				file = "project"
			}
			label := jsString(row.finding.Get("ruleId")) + " (" + file + ":" +
				jskit.NumberToString(positivePosition(row.finding.Get("line"))) + ") #" + strconv.Itoa(index+1)
			location := ""
			if row.file != "" {
				location = ` file="` + attribute(row.file) + `"`
			}
			cases = append(cases, `<testcase classname="loadwise.`+entry.Pillar+`" name="`+attribute(label)+`"`+location+`>`+
				`<failure type="`+row.level+`">`+escapeMarkup(jsString(row.finding.Get("message")))+`</failure></testcase>`)
		}
		for index, note := range coverage {
			location := ""
			if note.file != "" {
				location = ` file="` + attribute(note.file) + `"`
			}
			cases = append(cases, `<testcase classname="loadwise.`+entry.Pillar+`" name="Coverage #`+strconv.Itoa(index+1)+`"`+
				location+`><skipped message="`+attribute(jsString(note.reason))+`"/></testcase>`)
		}
		suites[entryIndex] = `<testsuite name="` + entry.Pillar + `" tests="` + strconv.Itoa(len(rows)+len(coverage)) +
			`" failures="` + strconv.Itoa(len(rows)) + `" skipped="` + strconv.Itoa(len(coverage)) + `">` +
			strings.Join(cases, "\n") + "</testsuite>"
	}
	return xmlDeclaration + "\n" + `<testsuites tests="` + strconv.Itoa(caseCount) + `" failures="` +
		strconv.Itoa(failureCount) + `">` + "\n" + strings.Join(suites, "\n") + "\n</testsuites>"
}

func (r *renderer) formatCheckstyle(entries []Entry) string {
	var files []string
	errorsByFile := map[string][]string{}
	add := func(file string, line string) {
		if _, ok := errorsByFile[file]; !ok {
			files = append(files, file)
		}
		errorsByFile[file] = append(errorsByFile[file], line)
	}
	for _, entry := range entries {
		for _, row := range r.locatedRows(entry) {
			severity := row.level
			if severity == "note" {
				severity = "info"
			}
			add(row.file, `<error line="`+jskit.NumberToString(row.line)+`" column="`+jskit.NumberToString(row.column)+`"`+
				` severity="`+severity+`" message="`+attribute(jsString(row.finding.Get("message")))+`"`+
				` source="loadwise.`+entry.Pillar+`.`+attribute(jsString(row.finding.Get("ruleId")))+`"/>`)
		}
		for _, note := range r.locatedCoverage(entry) {
			add(note.file, `<error line="1" severity="warning" message="`+attribute(jsString(note.reason))+`" source="`+
				r.tables.CoverageSource+`"/>`)
		}
	}
	blocks := make([]string, len(files))
	for index, file := range files {
		blocks[index] = `<file name="` + attribute(file) + `">` + "\n" + strings.Join(errorsByFile[file], "\n") + "\n</file>"
	}
	return xmlDeclaration + "\n" + `<checkstyle version="` + r.tables.ToolVersion + `">` + "\n" + strings.Join(blocks, "\n") +
		"\n</checkstyle>"
}
