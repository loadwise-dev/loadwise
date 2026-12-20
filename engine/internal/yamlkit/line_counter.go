// Port of node_modules/yaml/dist/parse/line-counter.js (npm yaml 2.9.1).
package yamlkit

// LineCounter tracks newlines during parsing in order to provide an efficient API for determining the
// one-indexed line and column for any offset within the input. Offsets are UTF-16 code units, like the
// parser's (see UTF16Length).
type LineCounter struct {
	LineStarts []int
}

// LinePosition is the `{ line, col }` of LinePos.
type LinePosition struct {
	Line   int
	Column int
}

// AddNewLine should be called in ascending order. Otherwise sort LineStarts before calling LinePos.
func (counter *LineCounter) AddNewLine(offset int) {
	counter.LineStarts = append(counter.LineStarts, offset)
}

// LinePos performs a binary search and returns the 1-indexed position of offset. If Line is 0,
// AddNewLine has never been called or offset is before the first known newline.
func (counter *LineCounter) LinePos(offset int) LinePosition {
	low := 0
	high := len(counter.LineStarts)
	for low < high {
		middle := (low + high) >> 1
		if counter.LineStarts[middle] < offset {
			low = middle + 1
		} else {
			high = middle
		}
	}
	if low < len(counter.LineStarts) && counter.LineStarts[low] == offset {
		return LinePosition{Line: low + 1, Column: 1}
	}
	if low == 0 {
		return LinePosition{Line: 0, Column: offset}
	}
	start := counter.LineStarts[low-1]
	return LinePosition{Line: low, Column: offset - start + 1}
}
