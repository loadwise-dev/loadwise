package fix

// Style of fixed rows. Without a formatter, the changed rows of a fix take the file's own style: its semicolons,
// indentation and string quotes, read from the rows no fix wrote. A style the file does not clearly follow stays as the
// fix wrote it.

import (
	"cmp"
	"slices"
	"sort"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/syntaxops"
)

const (
	dominantShare       = 0.8
	minimumStyleSamples = 3
	// Fix builders indent nested code by this many spaces on top of the indentation they copy from the file.
	builtIndentWidth = 2
	quoteCharacters  = `"'`
	// A statement starting with one of these would continue the one before it once that one's semicolon is gone.
	continuationStarts = "([`+-/<.*"
)

// dominant is the style the samples clearly follow.
func dominant[Style comparable](counts map[Style]int) (style Style, found bool) {
	total := 0
	for _, count := range counts {
		total += count
	}
	if total < minimumStyleSamples {
		return style, false
	}
	for candidate, count := range counts {
		if float64(count)/float64(total) >= dominantShare {
			return candidate, true
		}
	}
	return style, false
}

func indentationOf(row string) string { return row[:len(row)-len(strings.TrimLeft(row, " \t"))] }

func isAll(text, character string) bool { return text != "" && strings.Trim(text, character) == "" }

// indentationStyle is a tab, the file's run of spaces per level, or "".
func indentationStyle(samples []string) string {
	counts := map[string]int{}
	type step struct{ width, count int }
	var steps []step
	previousWidth := 0
	for _, indentation := range samples {
		switch {
		case isAll(indentation, "\t"):
			counts["\t"]++
		case isAll(indentation, " "):
			counts[" "]++
			if width := len(indentation) - previousWidth; width > 0 {
				index := slices.IndexFunc(steps, func(known step) bool { return known.width == width })
				if index < 0 {
					index = len(steps)
					steps = append(steps, step{width: width})
				}
				steps[index].count++
			}
			previousWidth = len(indentation)
		}
	}
	style, _ := dominant(counts)
	if style != " " {
		return style
	}
	slices.SortStableFunc(steps, func(left, right step) int { return right.count - left.count })
	if len(steps) == 0 {
		return ""
	}
	return strings.Repeat(" ", steps[0].width)
}

type textEdit struct {
	start, end int
	text       string
}

// styledFile is a file whose changed rows take its own style.
type styledFile struct {
	file, text string
	regions    []edit.StyleRegion
}

// styling is one file while its changed rows are restyled.
type styling struct {
	styledFile
	syntax     syntaxops.FileStyle
	rows       []string
	lineStarts []int
	regionOf   map[int]*edit.StyleRegion
	insideText map[int]bool
	edits      []textEdit
}

func newStyling(input styledFile, syntax syntaxops.FileStyle) *styling {
	s := &styling{styledFile: input, syntax: syntax, rows: edit.SplitRows(input.text), regionOf: map[int]*edit.StyleRegion{}, insideText: map[int]bool{}}
	start := 0
	for _, row := range s.rows {
		s.lineStarts = append(s.lineStarts, start)
		start += len(row) + 1
	}
	for index := range input.regions {
		for row := input.regions[index].Start; row < input.regions[index].End; row++ {
			s.regionOf[row] = &input.regions[index]
		}
	}
	// Rows that start inside a string, template or comment: their leading space belongs to that text.
	for _, row := range syntax.InsideText {
		s.insideText[row] = true
	}
	return s
}

func (s *styling) rowAt(offset int) int {
	return sort.Search(len(s.lineStarts), func(row int) bool { return s.lineStarts[row] > offset }) - 1
}

func (s *styling) outside(row int) bool { return s.regionOf[row] == nil }

// changed is false for a row equal to one its change replaced: that is unchanged code and keeps its text.
func (s *styling) changed(row int) bool {
	region := s.regionOf[row]
	return region != nil && !slices.ContainsFunc(region.BeforeRows, func(before string) bool {
		return strings.TrimSuffix(before, "\r") == strings.TrimSuffix(s.rows[row], "\r")
	})
}

func (s *styling) fileIndentation() string {
	var samples []string
	for _, row := range s.syntax.NodeStartRows {
		if s.outside(row) && !s.insideText[row] && jskit.Trim(s.rows[row]) != "" {
			samples = append(samples, indentationOf(s.rows[row]))
		}
	}
	return indentationStyle(samples)
}

// matchSemicolons adds or drops the semicolon that ends each changed statement. One is dropped only where the next code
// starts on a later line and could not continue the statement.
func (s *styling) matchSemicolons() {
	counts := map[bool]int{}
	for _, statement := range s.syntax.Statements {
		if s.outside(s.rowAt(statement.End - 1)) {
			counts[s.text[statement.End-1] == ';']++
		}
	}
	semicolons, found := dominant(counts)
	if !found {
		return
	}
	for _, statement := range s.syntax.Statements {
		end := statement.End
		if !s.changed(s.rowAt(end-1)) || semicolons == (s.text[end-1] == ';') {
			continue
		}
		if semicolons {
			s.edits = append(s.edits, textEdit{end, end, ";"})
			continue
		}
		continues := statement.NextCharacter != "" && strings.Contains(continuationStarts, statement.NextCharacter)
		if statement.ClosesAfter || statement.NewLineAfter && !continues {
			s.edits = append(s.edits, textEdit{end - 1, end, ""})
		}
	}
}

// matchQuotes swaps the quotes of changed strings that hold no quote, so no escape changes.
func (s *styling) matchQuotes() {
	quoted := func(literal syntaxops.StyleString) (quote, body string, plain bool) {
		raw := s.text[literal.Start:literal.End]
		if len(raw) < 2 {
			return "", "", false
		}
		quote, body = raw[:1], raw[1:len(raw)-1]
		return quote, body, strings.Contains(quoteCharacters, quote) && !strings.ContainsAny(body, quoteCharacters)
	}
	counts := map[string]int{}
	for _, literal := range s.syntax.Strings {
		// A string holding a quote has its quotes chosen for it.
		if quote, _, plain := quoted(literal); plain && s.outside(s.rowAt(literal.Start)) {
			counts[quote]++
		}
	}
	wanted, found := dominant(counts)
	if !found {
		return
	}
	for _, literal := range s.syntax.Strings {
		quote, body, plain := quoted(literal)
		if plain && quote != wanted && s.changed(s.rowAt(literal.Start)) && s.changed(s.rowAt(literal.End-1)) {
			s.edits = append(s.edits, textEdit{literal.Start, literal.End, wanted + body + wanted})
		}
	}
}

// matchIndentation re-indents the changed rows of a region that a builder nested in its own two-space unit, relative to
// the region's first row, whose indentation was copied from the file.
func (s *styling) matchIndentation(region edit.StyleRegion, style string) {
	if style == "" || style == strings.Repeat(" ", builtIndentWidth) {
		return
	}
	first := slices.IndexFunc(s.rows[region.Start:region.End], func(row string) bool { return jskit.Trim(row) != "" })
	if first < 0 {
		return
	}
	base := indentationOf(s.rows[region.Start+first])
	type nestedRow struct{ row, extra int }
	var nested []nestedRow
	for row := region.Start; row < region.End; row++ {
		extra, isNested := strings.CutPrefix(indentationOf(s.rows[row]), base)
		if !s.changed(row) || s.insideText[row] || jskit.Trim(s.rows[row]) == "" || !isNested {
			continue
		}
		if isAll(extra, " ") && len(extra)%builtIndentWidth == 0 {
			nested = append(nested, nestedRow{row, len(extra)})
		}
	}
	// Nesting only in steps of twice the builder's unit may already be the file's own four spaces.
	if !slices.ContainsFunc(nested, func(row nestedRow) bool { return row.extra%(2*builtIndentWidth) == builtIndentWidth }) {
		return
	}
	for _, found := range nested {
		start := s.lineStarts[found.row]
		s.edits = append(s.edits, textEdit{start, start + len(base) + found.extra, base + strings.Repeat(style, found.extra/builtIndentWidth)})
	}
}

// styled is the text with its changed rows restyled, before it is known to parse.
func (s *styling) styled() string {
	// The compiler also counts bare CR and Unicode separators. The regions count only LF.
	if s.syntax.SyntaxErrors > 0 || s.syntax.LineCount != len(s.rows) {
		return s.text
	}
	s.matchSemicolons()
	s.matchQuotes()
	indentation := s.fileIndentation()
	for _, region := range s.regions {
		s.matchIndentation(region, indentation)
	}
	slices.SortStableFunc(s.edits, func(left, right textEdit) int {
		return cmp.Or(right.start-left.start, right.end-left.end)
	})
	styled := s.text
	for _, change := range s.edits {
		styled = styled[:change.start] + change.text + styled[change.end:]
	}
	return styled
}

// inFileStyle is the file's text with its changed rows in the file's own style. It never adds or removes a row, so the
// rows each change owns stay the same.
func inFileStyle(input styledFile) (string, error) {
	if len(input.regions) == 0 {
		return input.text, nil
	}
	syntax, err := syntaxops.StyleOf(input.file, input.text)
	if err != nil {
		return "", err
	}
	styled := newStyling(input, syntax).styled()
	if styled == input.text {
		return styled, nil
	}
	diagnosis, err := syntaxops.Diagnose(input.file, styled)
	if err != nil {
		return "", err
	}
	if len(diagnosis.Syntax) > 0 {
		return input.text, nil
	}
	return styled, nil
}
