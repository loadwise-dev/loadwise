package edit

// Applies all changes of one fix to a text, which `maint --fix` does for one finding at a time.

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// PartiallyApplied refuses a fix when some of its edits are already present and others remain.
const PartiallyApplied = "only part of the fix is present"

// ApplyEvery is text with the changes of one file made. Unlike ApplyChanges it makes all of them or none: a change that is
// already in the file refuses the rest too. previous returns what this run wrote at the change's original location.
func ApplyEvery(text string, changes []Change, capture func(Change), previous func(int) (string, bool)) (string, error) {
	lines, contents := splitText(text)
	var located []locatedChange
	for index, change := range changes {
		// Once this run has rewritten the site, a nearby copy of the original belongs to a different site.
		if after, found := previous(index); found {
			if after != change.After {
				return "", changedSinceScan(change)
			}
			continue
		}
		row := LocateChange(contents, change, false)
		switch {
		case row == -1 && hasResult(contents, change), row != -1 && isChangeApplied(contents, row, change):
			continue
		case row == -1:
			return "", changedSinceScan(change)
		}
		located = append(located, locatedChange{row, len(jskit.SplitLines(change.Before)), jskit.SplitLines(change.After)})
	}
	if len(located) == 0 {
		return "", &Refused{Reason: AlreadyApplied}
	}
	if len(located) != len(changes) {
		return "", &Refused{Reason: PartiallyApplied}
	}
	located, err := lastFirst(located)
	if err != nil {
		return "", err
	}
	return rewritten(lines, contents, located, changes[0].File, capture), nil
}

// hasResult is true when what the change writes is already at its place.
func hasResult(lines []string, change Change) bool {
	if jskit.Trim(change.After) == "" {
		return false
	}
	change.Before = change.After
	return LocateChange(lines, change, false) != -1
}

// Relocated is an applied change that landed on another line than the report showed.
type Relocated struct {
	File               string
	ReportedLine, Line int
	Text               string
}

// RelocatedChanges pairs the applied changes with the reported ones by file and original text. reported has the lines as
// they are in the file now, shown the same changes with the lines the report showed. A repeated statement can so not be
// edited at another place without the reader seeing it.
func RelocatedChanges(reported, applied, shown []Change) []Relocated {
	taken := make([]bool, len(reported))
	var relocated []Relocated
	pair := func(change Change, exact bool) bool {
		for index, original := range reported {
			if taken[index] || original.Create || original.File != change.File || original.Before != change.Before ||
				exact && original.Line != change.Line {
				continue
			}
			taken[index] = true
			if shown[index].Line != change.Line {
				first, _, _ := strings.Cut(change.Before, unixLineEnd)
				relocated = append(relocated, Relocated{change.File, shown[index].Line, change.Line, jskit.Trim(first)})
			}
			return true
		}
		return false
	}
	// Exact matches first, so repeated statements keep their own line numbers.
	var rest []Change
	for _, change := range applied {
		if !pair(change, true) {
			rest = append(rest, change)
		}
	}
	for _, change := range rest {
		pair(change, false)
	}
	return relocated
}
