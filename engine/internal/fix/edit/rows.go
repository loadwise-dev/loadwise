package edit

import (
	"math"
	"slices"
	"strings"
)

// SplitRows splits text at LF alone; a carriage return stays with its row.
func SplitRows(text string) []string { return strings.Split(text, "\n") }

// Region says rows [First, BeforeEnd) of the old text became [First, AfterEnd) of the new one.
type Region struct{ First, BeforeEnd, AfterEnd int }

// ChangedRows is the span between the rows both texts start and end with.
func ChangedRows(before, after []string) Region {
	first := 0
	for first < len(before) && first < len(after) && before[first] == after[first] {
		first++
	}
	same := 0
	for same < len(before)-first && same < len(after)-first && before[len(before)-1-same] == after[len(after)-1-same] {
		same++
	}
	return Region{first, len(before) - same, len(after) - same}
}

// Hunk replaces rows [Start, End) with Rows.
type Hunk struct {
	Start, End int
	Rows       []string
}

const maxDiffCells = 4_000_000

// LineHunks are the hunks that turn before into after, or false when the changed region is too large to compare.
func LineHunks(before, after []string) ([]Hunk, bool) {
	region := ChangedRows(before, after)
	left, right := before[region.First:region.BeforeEnd], after[region.First:region.AfterEnd]
	if (len(left)+1)*(len(right)+1) > maxDiffCells {
		return nil, false
	}
	// Longest common subsequence lengths of the suffixes left[i..] and right[j..].
	width := len(right) + 1
	common := make([]uint32, (len(left)+1)*width)
	for i := len(left) - 1; i >= 0; i-- {
		for j := len(right) - 1; j >= 0; j-- {
			if left[i] == right[j] {
				common[i*width+j] = common[(i+1)*width+j+1] + 1
			} else {
				common[i*width+j] = max(common[(i+1)*width+j], common[i*width+j+1])
			}
		}
	}
	var hunks []Hunk
	var open *Hunk
	i, j := 0, 0
	for i < len(left) || j < len(right) {
		if i < len(left) && j < len(right) && left[i] == right[j] {
			if open != nil {
				hunks = append(hunks, *open)
				open = nil
			}
			i++
			j++
			continue
		}
		if open == nil {
			open = &Hunk{Start: region.First + i, End: region.First + i}
		}
		if j < len(right) && (i == len(left) || common[i*width+j+1] >= common[(i+1)*width+j]) {
			open.Rows = append(open.Rows, right[j])
			j++
		} else {
			i++
			open.End = region.First + i
		}
	}
	if open != nil {
		hunks = append(hunks, *open)
	}
	return hunks, true
}

// AppliedHunk says a change, named by Key, replaced Removed rows of the original from Row with Added rows.
type AppliedHunk struct {
	Key                 string
	Row, Removed, Added int
}

// Segment is a run of rows: unchanged original rows, or rows that the changes named by Owners wrote in place of
// OriginalLength original rows.
type Segment struct {
	Length, OriginalLength int
	Owners                 []string
}

// OpenEnded is the length of a segment that reaches an end nobody counted.
const OpenEnded = math.MaxInt32

func (segment Segment) isWritten() bool { return segment.Owners != nil }

func union(owners []string, more ...string) []string {
	for _, owner := range more {
		if !slices.Contains(owners, owner) {
			owners = append(owners, owner)
		}
	}
	return owners
}

// SegmentsOf divides a file's rows between the hunks and the unchanged rows around them.
func SegmentsOf(originalRows int, hunks []AppliedHunk) []Segment {
	ordered := slices.Clone(hunks)
	slices.SortStableFunc(ordered, func(left, right AppliedHunk) int { return left.Row - right.Row })
	var segments []Segment
	cursor := 0
	for _, hunk := range ordered {
		if hunk.Row > cursor {
			segments = append(segments, Segment{Length: hunk.Row - cursor, OriginalLength: hunk.Row - cursor})
		}
		segments = append(segments, Segment{hunk.Added, hunk.Removed, []string{hunk.Key}})
		cursor = hunk.Row + hunk.Removed
	}
	if originalRows > cursor {
		segments = append(segments, Segment{Length: originalRows - cursor, OriginalLength: originalRows - cursor})
	}
	return segments
}

// OwnedRange is rows [Start, End) that Owners wrote.
type OwnedRange struct {
	Start, End int
	Owners     []string
}

// RangesOf are the rows changes wrote, from the top.
func RangesOf(segments []Segment) []OwnedRange {
	var ranges []OwnedRange
	row := 0
	for _, segment := range segments {
		if segment.isWritten() {
			ranges = append(ranges, OwnedRange{row, row + segment.Length, segment.Owners})
		}
		row += segment.Length
	}
	return ranges
}

// BottomFirst merges overlapping or touching ranges and orders them from the bottom, so formatting one leaves the
// rows of the next unchanged.
func BottomFirst(ranges []OwnedRange) []OwnedRange {
	ordered := slices.Clone(ranges)
	slices.SortStableFunc(ordered, func(left, right OwnedRange) int { return left.Start - right.Start })
	var merged []OwnedRange
	for _, next := range ordered {
		if last := len(merged) - 1; last >= 0 && next.Start <= merged[last].End {
			merged[last].End = max(merged[last].End, next.End)
			merged[last].Owners = union(merged[last].Owners, next.Owners...)
			continue
		}
		merged = append(merged, OwnedRange{next.Start, next.End, slices.Clone(next.Owners)})
	}
	slices.Reverse(merged)
	return merged
}

// ReplaceRows replaces the segments under the region with its new rows, widened to whole written segments.
func ReplaceRows(segments []Segment, region Region, owners []string) []Segment {
	total := 0
	for _, segment := range segments {
		total += segment.Length
	}
	// An empty region (a formatter only inserted rows) belongs to the row it was inserted at, or the last row.
	coverStart, coverEnd := region.First, region.BeforeEnd
	if region.BeforeEnd <= region.First {
		coverStart = max(0, min(region.First, total-1))
		coverEnd = coverStart + 1
	}
	var before, covered, after []Segment
	place := func(start, end int, segment Segment) {
		switch {
		case end <= coverStart:
			before = append(before, segment)
		case start >= coverEnd:
			after = append(after, segment)
		default:
			covered = append(covered, segment)
		}
	}
	// Unchanged rows split at the edges of the region; rows a change wrote stay whole.
	placeUnchanged := func(from, end int) {
		for _, cut := range []int{coverStart, coverEnd, end} {
			if cut > from && cut <= end {
				place(from, cut, Segment{Length: cut - from, OriginalLength: cut - from})
				from = cut
			}
		}
	}
	row := 0
	for _, segment := range segments {
		end := row + segment.Length
		if segment.isWritten() {
			place(row, end, segment)
		} else {
			placeUnchanged(row, end)
		}
		row = end
	}
	if len(covered) == 0 {
		return slices.Clone(segments)
	}
	merged := Segment{Length: region.AfterEnd - region.BeforeEnd, Owners: union([]string{}, owners...)}
	for _, segment := range covered {
		merged.Length += segment.Length
		merged.OriginalLength += segment.OriginalLength
		merged.Owners = union(merged.Owners, segment.Owners...)
	}
	return slices.Concat(before, []Segment{merged}, after)
}

// ShownHunk is one change as it reads in the final file.
type ShownHunk struct {
	Line          int
	Before, After string
}

func plainRows(rows []string) string {
	plain := make([]string, len(rows))
	for index, row := range rows {
		plain[index] = strings.TrimSuffix(row, "\r")
	}
	return strings.Join(plain, "\n")
}

func rowsBetween(rows []string, start, end int) []string {
	return rows[min(start, len(rows)):min(end, len(rows))]
}

// OwnedHunks is, by owner, its original rows and the rows that replaced them.
func OwnedHunks(segments []Segment, originalRows, finalRows []string) map[string]ShownHunk {
	type span struct{ row, end, originalRow, originalEnd int }
	spans := map[string]span{}
	row, originalRow := 0, 0
	for _, segment := range segments {
		for _, owner := range segment.Owners {
			current, known := spans[owner]
			if !known {
				current = span{row: row, originalRow: originalRow}
			}
			current.end, current.originalEnd = row+segment.Length, originalRow+segment.OriginalLength
			spans[owner] = current
		}
		row += segment.Length
		originalRow += segment.OriginalLength
	}
	hunks := make(map[string]ShownHunk, len(spans))
	for owner, found := range spans {
		hunks[owner] = ShownHunk{
			Line:   found.originalRow + 1,
			Before: plainRows(rowsBetween(originalRows, found.originalRow, found.originalEnd)),
			After:  plainRows(rowsBetween(finalRows, found.row, found.end)),
		}
	}
	return hunks
}

// FollowSteps are the segments after each formatting step, where step index formatted range index of BottomFirst order.
func FollowSteps(segments []Segment, text string, steps []string) []Segment {
	ranges := BottomFirst(RangesOf(segments))
	previous := SplitRows(text)
	followed := slices.Clone(segments)
	for index, step := range steps {
		next := SplitRows(step)
		region := ChangedRows(previous, next)
		if region.First < len(previous) || len(previous) != len(next) {
			followed = ReplaceRows(followed, region, ranges[index].Owners)
		}
		previous = next
	}
	return followed
}

// Resized are the segments after a whole-file format that changed the height of each written segment by its delta, from
// the top.
func Resized(segments []Segment, deltas []int) []Segment {
	resized := slices.Clone(segments)
	written := 0
	for index := range resized {
		if resized[index].isWritten() {
			resized[index].Length += deltas[written]
			written++
		}
	}
	return resized
}

// StyleRegion is rows [Start, End) that changes wrote, with the rows they replaced.
type StyleRegion struct {
	Start, End int
	BeforeRows []string
}

// StyleRegions are the rows changes wrote; beforeRowsOf is given a segment and the original row it starts at.
func StyleRegions(segments []Segment, beforeRowsOf func(segment Segment, originalRow int) []string) []StyleRegion {
	var regions []StyleRegion
	row, originalRow := 0, 0
	for _, segment := range segments {
		if segment.isWritten() {
			regions = append(regions, StyleRegion{row, row + segment.Length, beforeRowsOf(segment, originalRow)})
		}
		row += segment.Length
		originalRow += segment.OriginalLength
	}
	return regions
}
