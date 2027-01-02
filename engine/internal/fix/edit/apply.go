// Package edit applies the changes of a fix to text. A fix stores the exact original lines, so it is applied only where
// those lines still exist; an edit made since the scan moves or removes them and the fix then refuses instead of
// guessing.
package edit

import (
	"errors"
	"fmt"
	iofs "io/fs"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// Change is one change of a fix.
type Change = sitefix.Change

const (
	// maxLineDrift is how far from the reported line the original lines may have moved because of edits elsewhere.
	maxLineDrift = 200
	// AlreadyApplied is the refusal of a fix whose every change is in the file.
	AlreadyApplied     = "already applied"
	overlappingChanges = "overlapping changes"
	windowsLineEnd     = "\r\n"
	unixLineEnd        = "\n"
)

// Refused is why a fix was not applied. OverlapFile is set when its changes overlap in that file.
type Refused struct{ Reason, OverlapFile string }

func (refused *Refused) Error() string { return refused.Reason }

// Options change how ApplyFix finds and reports changes.
type Options struct {
	// ExactLocation refuses unless every change is at its reported line.
	ExactLocation bool
	// Capture receives each change as it was applied, with the lines it really replaced.
	Capture func(Change)
}

// Files is what ApplyFix works through. Read returns nil, or a not-exist error, for a missing file; Write creates the
// folders above a new one.
type Files struct {
	Read  func(file string) (*string, error)
	Write func(file, text string) error
}

type textLine struct{ content, end string }

func linesWithEnds(text string) []textLine {
	var lines []textLine
	for {
		content, rest, found := strings.Cut(text, unixLineEnd)
		if !found {
			return append(lines, textLine{content: text})
		}
		line := textLine{content, unixLineEnd}
		if trimmed, carriage := strings.CutSuffix(content, "\r"); carriage {
			line = textLine{trimmed, windowsLineEnd}
		}
		lines = append(lines, line)
		text = rest
	}
}

func matchesAt(lines, expected []string, row int) bool {
	return row >= 0 && row+len(expected) <= len(lines) && slices.Equal(lines[row:row+len(expected)], expected)
}

// LocateChange is the row the change's original lines are at, or -1. The reported row comes first; without exact, a
// unique match nearby identifies a shifted edit.
func LocateChange(lines []string, change Change, exact bool) int {
	expected := jskit.SplitLines(change.Before)
	return locateRow(change.Line-1, len(lines)-len(expected), exact, func(row int) bool {
		return matchesAt(lines, expected, row)
	})
}

func locateRow(reported, last int, exact bool, matches func(int) bool) int {
	if reported >= 0 && reported <= last && matches(reported) {
		return reported
	}
	if exact {
		return -1
	}
	match := -1
	last = min(last, reported+maxLineDrift)
	for row := max(0, reported-maxLineDrift); row <= last; row++ {
		if row == reported || !matches(row) {
			continue
		}
		if match != -1 {
			return -1
		}
		match = row
	}
	return match
}

// isChangeApplied is true when the rewritten block already surrounds the original lines. Two findings can share one
// change, such as the same missing index, and an insertion keeps the lines it is made at.
func isChangeApplied(lines []string, row int, change Change) bool {
	after := jskit.SplitLines(change.After)
	for start := max(0, row+len(jskit.SplitLines(change.Before))-len(after)); start <= row; start++ {
		if matchesAt(lines, after, start) {
			return true
		}
	}
	return false
}

// orElse is JavaScript's `||` on texts.
func orElse(texts ...string) string {
	for _, text := range texts {
		if text != "" {
			return text
		}
	}
	return ""
}

func lineEndAt(lines []textLine, row int) string {
	if row < 0 || row >= len(lines) {
		return ""
	}
	return lines[row].end
}

func firstLineEnd(lines []textLine) string {
	for _, line := range lines {
		if line.end != "" {
			return line.end
		}
	}
	return ""
}

// replacementLines are the lines that replace `removed` lines at row, each with its own line end where it can keep it.
func replacementLines(lines []textLine, row, removed int, added []string, fallbackEnd string) []textLine {
	replaced := lines[row : row+removed]
	defaultEnd := orElse(firstLineEnd(replaced), lineEndAt(lines, row-1), lineEndAt(lines, row+removed), fallbackEnd)
	// Unchanged lines keep their own ending wherever they land; only the rest take it by position.
	keptFrom := make([]int, len(added))
	isKept := make([]bool, removed)
	next := 0
	for index, content := range added {
		keptFrom[index] = -1
		for at := next; at < removed; at++ {
			if replaced[at].content == content {
				keptFrom[index], isKept[at], next = at, true, at+1
				break
			}
		}
	}
	replacement := make([]textLine, len(added))
	decided := make([]bool, len(added))
	for index, content := range added {
		replacement[index].content = content
		source := -1
		switch {
		case keptFrom[index] >= 0:
			source = keptFrom[index]
		case index == len(added)-1:
			source = removed - 1
		case index < removed-1 && !isKept[index]:
			source = index
		}
		if source >= 0 {
			replacement[index].end, decided[index] = replaced[source].end, true
		}
	}
	// An inserted line takes the end of its neighbour in the replacement, not a distant one.
	for index := range replacement {
		if !decided[index] {
			replacement[index].end = orElse(lineEndAt(replacement, index-1), firstLineEnd(replacement[index+1:]), defaultEnd)
		}
	}
	// Only the file's last line may lack an end; one kept in the middle would join its neighbour.
	for index := range replacement[:len(replacement)-1] {
		replacement[index].end = orElse(replacement[index].end, defaultEnd)
	}
	// A block at an unterminated end of file keeps its last line unterminated, even one retained from earlier.
	if replaced[removed-1].end == "" && row+removed == len(lines) {
		replacement[len(replacement)-1].end = ""
	}
	return replacement
}

type locatedChange struct {
	row, removed int
	added        []string
}

// ApplyChanges is text with the changes of one file made, or a *Refused when the code no longer matches the scan.
func ApplyChanges(text string, changes []Change, options Options) (string, error) {
	lines, contents := splitText(text)
	located, err := locateChanges(contents, changes, options.ExactLocation)
	if err != nil {
		return "", err
	}
	return rewritten(lines, contents, located, changes[0].File, options.Capture), nil
}

func splitText(text string) (lines []textLine, contents []string) {
	lines = linesWithEnds(text)
	contents = make([]string, len(lines))
	for index, line := range lines {
		contents[index] = line.content
	}
	return lines, contents
}

// rewritten is the text of lines with the located changes made; located starts with the last one.
func rewritten(lines []textLine, contents []string, located []locatedChange, file string, capture func(Change)) string {
	fallbackEnd := unixLineEnd
	if slices.ContainsFunc(lines, func(line textLine) bool { return line.end == windowsLineEnd }) {
		fallbackEnd = windowsLineEnd
	}
	// From the last row up, so the rows of the rest still hold.
	for _, change := range located {
		replacement := replacementLines(lines, change.row, change.removed, change.added, fallbackEnd)
		original := contents[change.row : change.row+change.removed]
		lines = slices.Replace(lines, change.row, change.row+change.removed, replacement...)
		if capture != nil {
			capture(Change{File: file, Line: change.row + 1,
				Before: strings.Join(original, unixLineEnd), After: strings.Join(change.added, unixLineEnd)})
		}
	}
	var output strings.Builder
	for _, line := range lines {
		output.WriteString(line.content)
		output.WriteString(line.end)
	}
	return output.String()
}

// locateChanges finds the rows of every change, the last one first.
func locateChanges(lines []string, changes []Change, exact bool) ([]locatedChange, error) {
	var located []locatedChange
	mergedImports := jskit.NewMap[int, string]()
	for _, change := range changes {
		row := LocateChange(lines, change, exact)
		if row == -1 {
			if exact {
				return nil, changedSinceScan(change)
			}
			if err := collectImportChange(lines, change, mergedImports); err != nil {
				return nil, err
			}
			continue
		}
		if isChangeApplied(lines, row, change) {
			if exact {
				return nil, &Refused{Reason: fmt.Sprintf("the change at line %d is already in the file", change.Line)}
			}
			continue
		}
		located = append(located, locatedChange{row, len(jskit.SplitLines(change.Before)), jskit.SplitLines(change.After)})
	}
	for _, row := range mergedImports.Keys() {
		line, _ := mergedImports.Get(row)
		located = append(located, locatedChange{row, 1, []string{line}})
	}
	if len(located) == 0 {
		return nil, &Refused{Reason: AlreadyApplied}
	}
	return lastFirst(located)
}

// lastFirst orders the changes from the last row up and refuses those that overlap.
func lastFirst(located []locatedChange) ([]locatedChange, error) {
	slices.SortStableFunc(located, func(left, right locatedChange) int { return right.row - left.row })
	for index := 1; index < len(located); index++ {
		if located[index].row+located[index].removed > located[index-1].row {
			return nil, &Refused{Reason: overlappingChanges}
		}
	}
	return located, nil
}

func changedSinceScan(change Change) error {
	return &Refused{Reason: fmt.Sprintf("the code at line %d changed since the scan", change.Line)}
}

// createdText is the text of a new file. It refuses to overwrite a different one; an identical one means the fix was
// already applied.
func createdText(change Change, current *string) (string, error) {
	if current == nil {
		return change.After, nil
	}
	if slices.Equal(jskit.SplitLines(*current), jskit.SplitLines(change.After)) {
		return "", &Refused{Reason: AlreadyApplied}
	}
	return "", &Refused{Reason: "the file already exists with different content"}
}

// ApplyFix applies the changes file by file and returns the files it wrote. Every file is checked before any is
// written, so a stale fix never leaves a half-applied change. A fix that does not apply is a *Refused.
func ApplyFix(changes []Change, files Files, options Options) ([]string, error) {
	byFile := jskit.NewMap[string, []Change]()
	for _, change := range changes {
		group, _ := byFile.Get(change.File)
		byFile.Set(change.File, append(group, change))
	}
	type update struct{ file, text string }
	var updates []update
	for _, file := range byFile.Keys() {
		group, _ := byFile.Get(file)
		text, err := updatedText(file, group, files, options)
		var refused *Refused
		if errors.As(err, &refused) {
			// A file another fix already changed the same way, such as a shared batch helper, needs no write.
			if refused.Reason == AlreadyApplied && !options.ExactLocation {
				continue
			}
			named := &Refused{Reason: file + ": " + refused.Reason}
			if refused.Reason == overlappingChanges {
				named.OverlapFile = file
			}
			return nil, named
		}
		if err != nil {
			return nil, err
		}
		updates = append(updates, update{file, text})
	}
	if len(updates) == 0 {
		return nil, &Refused{Reason: AlreadyApplied}
	}
	written := make([]string, 0, len(updates))
	for _, update := range updates {
		if err := files.Write(update.file, update.text); err != nil {
			return nil, err
		}
		written = append(written, update.file)
	}
	return written, nil
}

func updatedText(file string, changes []Change, files Files, options Options) (string, error) {
	creates := slices.ContainsFunc(changes, func(change Change) bool { return change.Create })
	if creates && len(changes) > 1 {
		return "", &Refused{Reason: "a new file cannot take other changes"}
	}
	current, err := files.Read(file)
	if err != nil && !errors.Is(err, iofs.ErrNotExist) {
		return "", err
	}
	if !creates {
		if current == nil {
			return "", &Refused{Reason: "the file no longer exists"}
		}
		return ApplyChanges(*current, changes, options)
	}
	text, err := createdText(changes[0], current)
	if err == nil && options.Capture != nil {
		options.Capture(changes[0])
	}
	return text, err
}
