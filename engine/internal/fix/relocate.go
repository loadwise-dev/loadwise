package fix

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// appliedEdits is what a pass did to one file: its rows before and after, and the hunks between them from the top.
type appliedEdits struct {
	before, after []string
	hunks         []edit.AppliedHunk
}

// addedIndent is the whitespace an earlier pass added in front of every non-blank line of before at row, such as for a
// wrapping `try`. It is false when the lines differ.
func addedIndent(lines []string, row int, before []string) (string, bool) {
	if row < 0 || row+len(before) > len(lines) {
		return "", false
	}
	indent, found := strings.CutSuffix(lines[row], before[0])
	if !found || strings.Trim(indent, " \t") != "" || indent != "" && jskit.Trim(before[0]) == "" {
		return "", false
	}
	for offset, expected := range before {
		line := lines[row+offset]
		if expected == "" && indent != "" {
			if jskit.Trim(line) != "" {
				return "", false
			}
		} else if line != indent+expected {
			return "", false
		}
	}
	return indent, true
}

// editsOf is nil when the rows a change moved cannot be told. Formatting can extend beyond a captured hunk, so the
// shifts are used only if the text between the hunks still lines up.
func editsOf(update fixwrite.Edit, hunks []edit.AppliedHunk) *appliedEdits {
	if update.Before == nil {
		return nil
	}
	before := jskit.SplitLines(withoutByteOrderMark(*update.Before))
	after := jskit.SplitLines(withoutByteOrderMark(*update.After))
	ordered := slices.Clone(hunks)
	slices.SortStableFunc(ordered, func(left, right edit.AppliedHunk) int { return left.Row - right.Row })
	next, shift := 0, 0
	gapMatches := func(end int) bool {
		for row := next; row < end; row++ {
			if row+shift < 0 || row+shift >= len(after) || before[row] != after[row+shift] {
				return false
			}
		}
		return true
	}
	for _, hunk := range ordered {
		if hunk.Row+hunk.Removed > len(before) || !gapMatches(hunk.Row) {
			return nil
		}
		next = hunk.Row + hunk.Removed
		shift += hunk.Added - hunk.Removed
	}
	if len(before)+shift != len(after) || !gapMatches(len(before)) {
		return nil
	}
	return &appliedEdits{before, after, ordered}
}

// relocateChange is the change where the edits left its original lines, false when they are not there once.
func relocateChange(change edit.Change, edits *appliedEdits) (edit.Change, bool) {
	row := change.Line - 1
	before := jskit.SplitLines(change.Before)
	end := row + len(before)
	if indent, found := addedIndent(edits.before, row, before); !found || indent != "" {
		return change, false
	}
	shift := 0
	for _, hunk := range edits.hunks {
		if hunk.Row >= end {
			break
		}
		hunkEnd := hunk.Row + hunk.Removed
		if hunkEnd <= row {
			shift += hunk.Added - hunk.Removed
			continue
		}
		if row < hunk.Row || end > hunkEnd {
			return change, false
		}
		return relocateInsideHunk(change, edits, before, hunk, shift)
	}
	change.Line += shift
	return change, true
}

func relocateInsideHunk(change edit.Change, edits *appliedEdits, before []string, hunk edit.AppliedHunk, shift int) (edit.Change, bool) {
	for row := hunk.Row; row+len(before) <= hunk.Row+hunk.Removed; row++ {
		if _, found := addedIndent(edits.before, row, before); found && row != change.Line-1 {
			return change, false
		}
	}
	first, match, indent := hunk.Row+shift, -1, ""
	for row := first; row+len(before) <= first+hunk.Added; row++ {
		added, found := addedIndent(edits.after, row, before)
		if !found {
			continue
		}
		if match >= 0 {
			return change, false
		}
		match, indent = row, added
	}
	if match < 0 {
		return change, false
	}
	change.Line = match + 1
	if indent == "" {
		return change, true
	}
	// Indenting a template literal would change its value.
	if strings.Contains(change.Before, "`") || strings.Contains(change.After, "`") {
		return change, false
	}
	indented := jskit.SplitLines(change.After)
	for index, line := range indented {
		if line != "" {
			indented[index] = indent + line
		}
	}
	change.Before = strings.Join(edits.after[match:match+len(before)], "\n")
	change.After = strings.Join(indented, "\n")
	return change, true
}

// relocated is the candidate against the files as the last pass left them, or nil.
func (r *run) relocated(candidate *Candidate, prior map[string]*appliedEdits) (*Candidate, error) {
	moved := &Candidate{Finding: candidate.Finding, moved: true}
	for _, change := range candidate.Changes {
		file, err := r.targetKey(change.File)
		if err != nil {
			return nil, err
		}
		edits, edited := prior[file]
		if !edited {
			moved.Changes = append(moved.Changes, change)
			continue
		}
		if change.Create || edits == nil {
			return nil, nil
		}
		next, found := relocateChange(matchingChange(change), edits)
		if !found {
			return nil, nil
		}
		moved.Changes = append(moved.Changes, next)
	}
	return moved, nil
}

// relocateDeferred separates the deferred fixes that the next pass can apply from those left for the next run.
func (r *run) relocateDeferred(deferred []refusedCandidate, prior map[string]*appliedEdits) (split, error) {
	var result split
	for _, item := range deferred {
		moved, err := r.relocated(item.candidate, prior)
		if err != nil {
			return result, err
		}
		reason := item.reason
		if moved != nil {
			if reason, err = r.trialRefusal([]*Candidate{moved}, item.reason); err != nil {
				return result, err
			}
		}
		if moved != nil && reason == "" {
			result.kept = append(result.kept, moved)
		} else {
			result.refused = append(result.refused, refusedCandidate{item.candidate, reason})
		}
	}
	return result, nil
}
