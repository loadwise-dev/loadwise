package formats

import (
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

type reportSummary struct {
	rows     [][]string
	coverage []string
	summary  string
}

// rowLocation is the file, line and column of a row, or "Project" for one without a file.
func rowLocation(row reportRow) string {
	if row.file == "" {
		return "Project"
	}
	parts := []string{row.file}
	for _, position := range []string{"line", "column"} {
		if value := row.finding.Get(position); !jsv.IsUndefined(value) {
			parts = append(parts, joinPart(value))
		}
	}
	return strings.Join(parts, ":")
}

func (r *renderer) summarize(entries []Entry) reportSummary {
	var summary reportSummary
	for _, entry := range entries {
		for _, row := range r.reportRows(entry) {
			summary.rows = append(summary.rows, []string{
				row.pillar, rowLocation(row), jsString(row.finding.Get("ruleId")), row.level, jsString(row.finding.Get("message")),
			})
		}
	}
	for _, entry := range entries {
		for _, note := range r.coverageNotes(entry) {
			parts := []string{note.pillar}
			if note.file != "" {
				parts = append(parts, note.file)
			}
			if reason := note.reason; jsv.Truthy(reason) {
				parts = append(parts, jsString(reason))
			}
			summary.coverage = append(summary.coverage, strings.Join(parts, " — "))
		}
	}
	scanned := 0
	for _, entry := range entries {
		if entry.Report != nil {
			scanned++
		}
	}
	summary.summary = summaryLine(len(summary.rows), scanned, len(entries))
	return summary
}

func summaryLine(findings, ran, selected int) string {
	plural := "s"
	if findings == 1 {
		plural = ""
	}
	return strconv.Itoa(findings) + " finding" + plural + ". " + strconv.Itoa(ran) + " of " + strconv.Itoa(selected) +
		" selected checkers ran."
}

// markdownCell escapes a table cell; "@" and a "#" before a digit become entities so a pull-request comment does not
// mention people or link issues from scanned text.
func markdownCell(cell string) string {
	var flattened strings.Builder
	for index := 0; index < len(cell); index++ {
		if cell[index] != '\r' && cell[index] != '\n' {
			flattened.WriteByte(cell[index])
			continue
		}
		for index+1 < len(cell) && (cell[index+1] == '\r' || cell[index+1] == '\n') {
			index++
		}
		flattened.WriteByte(' ')
	}
	escaped := escapeMarkup(flattened.String())
	var out strings.Builder
	for index := 0; index < len(escaped); index++ {
		character := escaped[index]
		switch {
		case strings.IndexByte("`|[]_*\\@", character) >= 0,
			character == '#' && index+1 < len(escaped) && escaped[index+1] >= '0' && escaped[index+1] <= '9':
			out.WriteString("&#" + strconv.Itoa(int(character)) + ";")
		default:
			out.WriteByte(character)
		}
	}
	return out.String()
}

var headings = []string{"Checker", "Location", "Rule", "Level", "Finding"}

func (r *renderer) formatMarkdown(entries []Entry) string {
	summary := r.summarize(entries)
	lines := []string{"# Loadwise report", "", summary.summary, ""}
	if len(summary.coverage) > 0 {
		lines = append(lines, "## Coverage", "")
		for _, note := range summary.coverage {
			lines = append(lines, "- "+markdownCell(note))
		}
		lines = append(lines, "")
	}
	if len(summary.rows) > 0 {
		lines = append(lines, "| "+strings.Join(headings, " | ")+" |", "| --- | --- | --- | --- | --- |")
		for _, cells := range summary.rows {
			escaped := make([]string, len(cells))
			for index, cell := range cells {
				escaped[index] = markdownCell(cell)
			}
			lines = append(lines, "| "+strings.Join(escaped, " | ")+" |")
		}
	}
	return jskit.TrimEnd(strings.Join(lines, "\n"))
}

func (r *renderer) formatHTML(entries []Entry) string {
	summary := r.summarize(entries)
	lines := []string{
		"<!doctype html>",
		`<html lang="en"><head><meta charset="utf-8">`,
		`<meta name="viewport" content="width=device-width, initial-scale=1">`,
		`<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">`,
		"<title>Loadwise report</title>",
		"<style>body{font:1rem/1.5 system-ui,sans-serif;margin:2rem;overflow-wrap:anywhere}table{border-collapse:collapse;width:100%}th,td{padding:.55rem;border-bottom:1px solid #888;text-align:left;vertical-align:top}td{white-space:pre-wrap}</style>",
		"</head><body><main>",
		"<h1>Loadwise report</h1>",
		"<p>" + summary.summary + "</p>",
	}
	if len(summary.coverage) > 0 {
		lines = append(lines, "<h2>Coverage</h2>", "<ul>")
		for _, note := range summary.coverage {
			lines = append(lines, "<li>"+escapeMarkup(note)+"</li>")
		}
		lines = append(lines, "</ul>")
	}
	if len(summary.rows) > 0 {
		var head strings.Builder
		for _, heading := range headings {
			head.WriteString(`<th scope="col">` + heading + "</th>")
		}
		lines = append(lines, "<h2>Findings</h2>", "<table><thead><tr>"+head.String()+"</tr></thead>", "<tbody>")
		for _, cells := range summary.rows {
			var row strings.Builder
			row.WriteString("<tr>")
			for _, cell := range cells {
				row.WriteString("<td>" + escapeMarkup(cell) + "</td>")
			}
			row.WriteString("</tr>")
			lines = append(lines, row.String())
		}
		lines = append(lines, "</tbody></table>")
	}
	lines = append(lines, "</main></body></html>")
	return strings.Join(lines, "\n")
}
