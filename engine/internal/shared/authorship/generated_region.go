package authorship

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const generatedRegionReason = "This code sits between the markers of a generated block in this file. Change the source that the block is generated from."

const titleDecoration = " \t=═─—–*#:([-"

var (
	commentStart = `^(?://|#|/\*|\*|<!--)[\s=═─*#-]*`
	// Only the kind of block can follow its name, so "End user" does not close a block about users.
	closingEnd = `(?:\s+(?:auto[- ]?)?(?:generated|code|block|section|region|content))*[\s=═─*#>:-]*(?:\*/|-->)?$`
	// The line that opens a block which a script rewrites: it says that the block is generated and not to be edited.
	regionOpening = regexp.MustCompile(`(?i)` + commentStart + `(.*?)\bgenerated\b.*\bdo\s+not\s+(?:edit|modify)\b`)
	regionKeyword = regexp.MustCompile(`(?i)^(?:begin|start)(?:\s+of)?\b`)
	// What is left of "auto-generated" in front of that word.
	autoPrefix = regexp.MustCompile(`(?i)(?:^|[\s(\[])auto$`)
	// The spellings of the word, so that most files and lines never reach a pattern.
	generatedWords = []string{"generated", "GENERATED", "Generated"}
)

// lineRange is a block of lines, both ends included.
type lineRange struct{ first, last int }

// inGeneratedRegion tells whether a line of file sits between the opening and the closing marker of a generated block.
// The rest of such a file is written by hand.
func (copies *Judge) inGeneratedRegion(file string, line int) bool {
	for _, region := range copies.generatedRegions(file) {
		if line > region.first && line < region.last {
			return true
		}
	}
	return false
}

func (copies *Judge) generatedRegions(file string) []lineRange {
	regions, checked := copies.regions[file]
	if !checked {
		regions = markedRegions(copies.text(file))
		copies.regions[file] = regions
	}
	return regions
}

// markedRegions reads the blocks that open and close with a marker. A marker that nothing closes marks nothing, and
// neither does one at the start of a template string: that is the script which writes the block.
func markedRegions(text string) []lineRange {
	if !containsAny(text, generatedWords) {
		return nil
	}
	var regions []lineRange
	var closing *regexp.Regexp
	number, first := 0, 0
	previous := ""
	for line := range strings.Lines(text) {
		number++
		line = strings.TrimSpace(line)
		if closing != nil && closing.MatchString(line) {
			regions = append(regions, lineRange{first, number})
			closing = nil
		} else if opened := regionClosing(line); opened != nil && !strings.HasSuffix(previous, "`") && (closing == nil || closing.String() == opened.String()) {
			// The same marker again means that nothing closed the first one, so what lies between them is not proven.
			closing, first = opened, number
		}
		previous = line
	}
	return regions
}

// regionClosing returns what closes the block that line opens, or nil for a line that opens none. The closing marker
// repeats the name of the block, so a header of a whole file opens nothing.
func regionClosing(line string) *regexp.Regexp {
	if !containsAny(line, generatedWords) {
		return nil
	}
	opening := regionOpening.FindStringSubmatch(line)
	if opening == nil {
		return nil
	}
	title := strings.Trim(opening[1], titleDecoration)
	title = strings.TrimRight(autoPrefix.ReplaceAllString(title, ""), titleDecoration)
	keyword := regionKeyword.FindString(title)
	title = strings.TrimSpace(title[len(keyword):])
	switch {
	case title != "":
		return regexp.MustCompile(`(?i)` + commentStart + `end(?:\s+of)?\s+(?:the\s+)?` + regexp.QuoteMeta(title) + closingEnd)
	case keyword != "":
		return regexp.MustCompile(`(?i)` + commentStart + `end(?:\s+of)?\s+(?:the\s+)?(?:auto[- ]?)?generated\b`)
	}
	return nil
}
