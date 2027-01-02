package text

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// JavaScript's `.` (any character but a line terminator) and `\S` (not a JavaScript whitespace character), which
// differ from RE2's.
const (
	jsDot      = `[^\n\r\x{2028}\x{2029}]`
	jsNotSpace = `[^\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`
)

var (
	checkFindingLine = regexp.MustCompile(`^((?:` + jsNotSpace + jsDot + `*:\d+(?::\d+)? )?\[[a-z][a-z0-9-]*(?: #[0-9a-f-]+)?\] (?:critical|high|medium|low)): (` + jsDot + `*)$`)
	groupedCount     = regexp.MustCompile(`^(` + jsDot + `*) \((\d+ findings)\)$`)
	packageHeading   = regexp.MustCompile(`^-- ` + jsDot + `+ --$`)
	summaryLine      = regexp.MustCompile(`^\d+ (?:(?:source |graph )?file\(s\)(?: checked| compared)?, \d+ |(?:new |contextual |lower-confidence )?finding\(s\) )`)
	needsReviewLine  = regexp.MustCompile(`^Needs review \(lower confidence\): \d+ finding\(s\)$`)
	noChangesLine    = regexp.MustCompile(`^No (?:new findings in changed lines|changed files to check)\.$`)
	// countedWord drops JavaScript's (?<!\d) lookbehind: the leftmost match always starts a run of digits, and every
	// match ends in ")", so the lookbehind can never reject one.
	countedWord = regexp.MustCompile(`(\d+) ((?:(?:source|graph|new|contextual|lower-confidence|contract|breaking) )?(?:file|finding|change))\(s\)`)
)

const (
	singleWarning     = "1 finding(s) are warnings and do not affect the exit code."
	explanationLabel  = "  Why: "
	maximumCheckWidth = 100
)

// findingLineParts matches checkFindingLine. Most lines of a large report are locations, examples and diffs, so the
// text every match holds is looked for first: the regular expressions cost several microseconds a line.
func findingLineParts(line string) []string {
	for _, severity := range []string{"] critical: ", "] high: ", "] medium: ", "] low: "} {
		if strings.Contains(line, severity) {
			return checkFindingLine.FindStringSubmatch(line)
		}
	}
	return nil
}

func isSummaryLine(line string) bool {
	if line == "" {
		return false
	}
	switch first := line[0]; {
	case first >= '0' && first <= '9':
		return summaryLine.MatchString(line)
	case first == 'N':
		return needsReviewLine.MatchString(line) || noChangesLine.MatchString(line)
	}
	return false
}

func explainLines(message string, columns int) []string {
	width := max(1, min(columns, maximumCheckWidth)-len(explanationLabel))
	hanging := strings.Repeat(" ", len(explanationLabel))
	lines := WrapWords(message, width)
	for index := range lines {
		if index == 0 {
			lines[index] = explanationLabel + lines[index]
		} else {
			lines[index] = hanging + lines[index]
		}
	}
	return lines
}

// FormatCheckText is formatCheckText: a checker's text report laid out for the combined report, each finding's
// explanation wrapped under its heading and the summary lines prefixed with the checker's title. columns is the
// terminal width (0 for none, which means 100).
func FormatCheckText(text string, columns int, title string) string {
	return formatCheckText(text, columns, title, 0)
}

func formatCheckText(text string, columns int, title string, maxLines int) string {
	if columns == 0 {
		columns = maximumCheckWidth
	}
	prefix := ""
	if title != "" {
		prefix = title + ": "
	}
	source := strings.Split(text, "\n")
	lines := make([]string, 0, len(source)+len(source)/2)
	lastFilled := func() bool { return len(lines) > 0 && lines[len(lines)-1] != "" }
	reportedFindings := false
	summaryStart := -1
	for _, line := range source {
		if finding := findingLineParts(line); finding != nil {
			summaryStart = -1
			if reportedFindings && lastFilled() {
				lines = append(lines, "")
			}
			heading, explanation := finding[1], finding[2]
			var group []string
			if strings.HasPrefix(heading, "[") {
				group = groupedCount.FindStringSubmatch(explanation)
			}
			if group != nil {
				lines = append(lines, heading+" ("+group[2]+")")
				lines = append(lines, explainLines(group[1], columns)...)
			} else {
				lines = append(lines, heading)
				lines = append(lines, explainLines(explanation, columns)...)
			}
			reportedFindings = true
			continue
		}
		switch {
		case strings.HasPrefix(line, "-- ") && packageHeading.MatchString(line):
			if lastFilled() {
				lines = append(lines, "")
			}
			lines = append(lines, line)
			reportedFindings = false
		case isSummaryLine(line):
			if reportedFindings && lastFilled() {
				lines = append(lines, "")
			}
			if summaryStart < 0 && !needsReviewLine.MatchString(line) {
				summaryStart = len(lines)
			}
			if line == singleWarning {
				lines = append(lines, prefix+"1 finding is a warning and does not affect the exit code.")
			} else {
				lines = append(lines, prefix+countedWord.ReplaceAllStringFunc(line, pluralize))
			}
			reportedFindings = false
		default:
			lines = append(lines, line)
		}
	}
	return truncateSectionText(lines, maxLines, summaryStart)
}

func pluralize(match string) string {
	parts := countedWord.FindStringSubmatch(match)
	count, word := parts[1], parts[2]
	if count == "1" {
		return count + " " + word
	}
	return count + " " + word + "s"
}

// jsTrimmedEmpty is !text.trim().
func jsTrimmedEmpty(text string) bool { return jskit.Trim(text) == "" }
