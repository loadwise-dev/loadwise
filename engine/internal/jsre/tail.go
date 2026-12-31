package jsre

import (
	"slices"

	"github.com/dlclark/regexp2"
)

// ExecTail is Exec(text[byteOffset:]) for a text prepared once. A loop that matches what is left of a text must not
// decode that rest on every turn, which makes it quadratic. The match's offsets count from byteOffset. The literal
// prefilter is skipped: it reads the whole rest.
func (r *Regexp) ExecTail(input *Input, byteOffset int) *Match {
	if byteOffset < 0 || byteOffset > len(input.text) {
		return nil
	}
	text := input.text[byteOffset:]
	from := byteOffset
	if input.starts != nil {
		if byteOffset < len(input.text) && splitsCharacter(input.text, byteOffset) {
			return r.Exec(text)
		}
		from, _ = slices.BinarySearch(input.starts, byteOffset)
	}
	if !r.possibleAtStart(text) {
		return nil
	}
	engine, characters := r.prepared(input, byteOffset)
	characters = characters[from:]
	found := checkedMatch(func() (*regexp2.Match, error) { return engine.FindRunesMatchStartingAt(characters, 0) })
	if found == nil {
		return nil
	}
	index := found.Index
	if input.starts != nil {
		index = len(text)
		if from+found.Index < len(input.starts) {
			index = input.starts[from+found.Index] - byteOffset
		}
	}
	return r.matchOf(index, text, len(characters), found)
}
