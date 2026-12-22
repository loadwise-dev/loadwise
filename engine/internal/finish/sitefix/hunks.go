package sitefix

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

const bom = "\uFEFF"

// HunkEdit is an edit as hunks see it (fix-hunks CommentableEdit): a why-comment insertion is flagged Comment and never
// widens a hunk.
type HunkEdit struct {
	Edit
	Comment bool
}

// HunkEdits wraps plain edits.
func HunkEdits(edits []Edit) []HunkEdit {
	wrapped := make([]HunkEdit, len(edits))
	for index, edit := range edits {
		wrapped[index] = HunkEdit{Edit: edit}
	}
	return wrapped
}

// Change is one rendered hunk of a fix (FixChange): the original rows from Line and their rewrite, or a created file.
type Change struct {
	File   string
	Line   int
	Before string
	After  string
	Create bool
}

// Object is the change as the JavaScript object { file, line, before, after, create? }.
func (c Change) Object() *jsv.Object {
	object := jsv.NewObject(
		jsv.Member{Key: "file", Value: c.File},
		jsv.Member{Key: "line", Value: float64(c.Line)},
		jsv.Member{Key: "before", Value: c.Before},
		jsv.Member{Key: "after", Value: c.After},
	)
	if c.Create {
		object.Set("create", true)
	}
	return object
}

// ChangeOf reads a change object back.
func ChangeOf(object *jsv.Object) Change {
	line, _ := object.Int("line")
	create, _ := object.Bool("create")
	return Change{File: object.Str("file"), Line: line, Before: object.Str("before"), After: object.Str("after"), Create: create}
}

// ApplyEdits is fix-hunks applyEdits: the old span is replaced before inserting at its start, and insertions at one
// position keep their input order.
func ApplyEdits(text string, edits []Edit) string {
	order := make([]int, len(edits))
	for index := range order {
		order[index] = index
	}
	slices.SortStableFunc(order, func(left, right int) int {
		a, b := edits[left], edits[right]
		if a.Start != b.Start {
			return b.Start - a.Start
		}
		if a.End != b.End {
			return b.End - a.End
		}
		return right - left
	})
	result := text
	for _, index := range order {
		edit := edits[index]
		// Offsets past the text clamp, as String.prototype.slice does.
		start, end := min(max(edit.Start, 0), len(result)), min(max(edit.End, 0), len(result))
		result = result[:start] + edit.NewText + result[end:]
	}
	return result
}

func overlapping(edits []Edit) bool {
	sorted := slices.Clone(edits)
	slices.SortStableFunc(sorted, func(left, right Edit) int {
		if left.Start != right.Start {
			return left.Start - right.Start
		}
		return left.End - right.End
	})
	for index := 1; index < len(sorted); index++ {
		if sorted[index].Start < sorted[index-1].End {
			return true
		}
	}
	return false
}

// ValidFix is fix-hunks validFix: the edits are in bounds, do not overlap, and leave a JavaScript or TypeScript file
// with no more syntax errors than it had.
func ValidFix(file *File, edits []Edit) bool {
	if len(edits) == 0 || overlapping(edits) {
		return false
	}
	for _, edit := range edits {
		if edit.Start < 0 || edit.End > len(file.Text) || edit.Start > edit.End {
			return false
		}
	}
	if file.Source == nil {
		return true
	}
	return ParseErrorCount(file.Absolute, file.ScriptKind, ApplyEdits(file.Text, edits)) <= len(file.Source.Diagnostics())
}

// Normalize is fix-hunks normalize: CRLF line breaks become LF.
func Normalize(text string) string { return strings.ReplaceAll(text, "\r\n", "\n") }

// lineEnd is the offset just past the last character of the row, before its line break.
func lineEnd(file *File, row int) int {
	if row+1 >= len(file.LineStarts) {
		return len(file.Text)
	}
	next := file.LineStarts[row+1]
	if next >= 2 && file.Text[next-2] == '\r' {
		return next - 2
	}
	return next - 1
}

type hunkGroup struct {
	firstRow, lastRow int
	edits             []HunkEdit
}

// Hunks is fix-hunks hunksFor: groups edits into hunks and renders each as the original and rewritten rows. A
// why-comment insertion joins the hunk that holds its row, or forms its own, without widening any hunk.
func Hunks(file *File, edits []HunkEdit, joinDistance int) []Change {
	sorted := slices.Clone(edits)
	slices.SortStableFunc(sorted, func(left, right HunkEdit) int { return left.Start - right.Start })
	var groups []*hunkGroup
	for _, edit := range sorted {
		if edit.Comment {
			continue
		}
		firstRow := LineOf(file.LineStarts, edit.Start)
		lastRow := LineOf(file.LineStarts, edit.End)
		if len(groups) > 0 && firstRow-groups[len(groups)-1].lastRow <= joinDistance {
			group := groups[len(groups)-1]
			group.edits = append(group.edits, edit)
			group.lastRow = max(group.lastRow, lastRow)
		} else {
			groups = append(groups, &hunkGroup{firstRow: firstRow, lastRow: lastRow, edits: []HunkEdit{edit}})
		}
	}
	for _, edit := range sorted {
		if !edit.Comment {
			continue
		}
		row := LineOf(file.LineStarts, edit.Start)
		index := slices.IndexFunc(groups, func(group *hunkGroup) bool { return group.firstRow <= row && row <= group.lastRow })
		if index >= 0 {
			groups[index].edits = append(groups[index].edits, edit)
		} else {
			groups = append(groups, &hunkGroup{firstRow: row, lastRow: row, edits: []HunkEdit{edit}})
		}
	}
	slices.SortStableFunc(groups, func(left, right *hunkGroup) int { return left.firstRow - right.firstRow })
	crlf := strings.Contains(file.Text, "\r\n")
	changes := make([]Change, 0, len(groups))
	for _, group := range groups {
		start := file.LineStarts[group.firstRow]
		end := lineEnd(file, group.lastRow)
		before := file.Text[start:end]
		mark := ""
		if group.firstRow == 0 && strings.HasPrefix(before, bom) {
			mark = bom
		}
		codeStart := start + len(mark)
		ordered := group.edits
		if mark != "" {
			ordered = slices.Clone(ordered)
			slices.SortStableFunc(ordered, func(left, right HunkEdit) int { return left.Start - right.Start })
		}
		shifted := make([]Edit, len(ordered))
		for index, edit := range ordered {
			text := edit.NewText
			// Builders write "\n"; the rows they insert take the file's line ending.
			if crlf {
				text = strings.ReplaceAll(Normalize(text), "\n", "\r\n")
			}
			shifted[index] = Edit{Start: max(0, edit.Start-codeStart), End: max(0, edit.End-codeStart), NewText: text}
		}
		after := mark + ApplyEdits(before[len(mark):], shifted)
		changes = append(changes, Change{File: file.Name, Line: group.firstRow + 1, Before: before, After: after})
	}
	return changes
}
