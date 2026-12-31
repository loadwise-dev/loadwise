package filesci

import (
	"bytes"
	"regexp"
	"regexp/syntax"
	"runtime"
	"slices"
	"sync/atomic"

	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
)

// A search with `git grep` runs its regular expression over every byte of the repository, seconds of processor time in
// a large one. This prefilter finds the few files that can match, so that git has only those left to decide: which
// files are binary, for one, depends on the repository's attributes.

const (
	// maxPrefixes and maxPrefixLength bound the literal starts taken from a pattern.
	maxPrefixes     = 256
	maxPrefixLength = 8
	// shiftWindow is the length of the starts the shift table looks at, and blockLength what it reads at once.
	shiftWindow = 3
	blockLength = 2
	// maxPrefilterBytes is the largest file read here. A larger one is left to git.
	maxPrefilterBytes  = 4 << 20
	maxPrefilterReader = 8
)

// textPrefilter finds where a text can match a pattern whose every match starts with one of a few literals.
type textPrefilter struct {
	// shifts is how far the search may move on for the last two bytes of the window: 0 at a possible start.
	shifts [1 << 16]uint8
	starts map[string][][]byte
	// atStart is the pattern, anchored.
	atStart *regexp.Regexp
}

// newTextPrefilter returns nil for a pattern without enough literal text at the start of each match. The pattern is
// one that POSIX extended and Go syntax read alike.
func newTextPrefilter(pattern string) *textPrefilter {
	parsed, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return nil
	}
	prefixes, _ := literalPrefixes(parsed)
	filter := &textPrefilter{starts: map[string][][]byte{}, atStart: regexp.MustCompile("^(?:" + pattern + ")")}
	for pair := range filter.shifts {
		filter.shifts[pair] = shiftWindow - blockLength + 1
	}
	for _, prefix := range prefixes {
		if len(prefix) < shiftWindow {
			return nil
		}
		start := prefix[:shiftWindow]
		filter.starts[start] = append(filter.starts[start], []byte(prefix))
		for index := 0; index+blockLength <= shiftWindow; index++ {
			pair := int(start[index])<<8 | int(start[index+1])
			filter.shifts[pair] = min(filter.shifts[pair], uint8(shiftWindow-blockLength-index))
		}
	}
	return filter
}

// literalPrefixes lists texts of which every match of the expression starts with one; whole says that they are its
// matches in full, so that what follows the expression may extend them.
func literalPrefixes(expression *syntax.Regexp) (prefixes []string, whole bool) {
	switch expression.Op {
	case syntax.OpLiteral:
		if expression.Flags&syntax.FoldCase == 0 {
			text := string(expression.Rune)
			return []string{text[:min(len(text), maxPrefixLength)]}, len(text) <= maxPrefixLength
		}
	case syntax.OpCharClass:
		for index := 0; index < len(expression.Rune); index += 2 {
			for character := expression.Rune[index]; character <= expression.Rune[index+1]; character++ {
				if len(prefixes) == maxPrefixes {
					return []string{""}, false
				}
				prefixes = append(prefixes, string(character))
			}
		}
		return prefixes, true
	case syntax.OpCapture:
		return literalPrefixes(expression.Sub[0])
	case syntax.OpRepeat, syntax.OpPlus:
		if expression.Op == syntax.OpPlus || expression.Min > 0 {
			prefixes, _ = literalPrefixes(expression.Sub[0])
			return prefixes, false
		}
	case syntax.OpAlternate:
		whole = true
		for _, branch := range expression.Sub {
			found, complete := literalPrefixes(branch)
			prefixes, whole = append(prefixes, found...), whole && complete
		}
		return prefixes, whole
	case syntax.OpConcat:
		prefixes = []string{""}
		for _, part := range expression.Sub {
			// Starts that are long enough grow by literal text only, which does not multiply them.
			longEnough := len(slices.MinFunc(prefixes, byLength)) >= shiftWindow
			found, complete := literalPrefixes(part)
			if len(prefixes)*len(found) > maxPrefixes || (longEnough && len(found) > 1) {
				return prefixes, false
			}
			extended := make([]string, 0, len(prefixes)*len(found))
			for _, prefix := range prefixes {
				for _, next := range found {
					extended = append(extended, prefix+next)
				}
			}
			prefixes = extended
			if !complete || len(slices.MaxFunc(prefixes, byLength)) >= maxPrefixLength {
				return prefixes, false
			}
		}
		return prefixes, true
	}
	return []string{""}, false
}

func byLength(left, right string) int { return len(left) - len(right) }

// canMatch reports whether the pattern matches somewhere in the text.
func (filter *textPrefilter) canMatch(text []byte) bool {
	for index := 0; index+shiftWindow <= len(text); {
		shift := filter.shifts[int(text[index+shiftWindow-2])<<8|int(text[index+shiftWindow-1])]
		if shift > 0 {
			index += int(shift)
			continue
		}
		rest := text[index:]
		if slices.ContainsFunc(filter.starts[string(rest[:shiftWindow])], func(prefix []byte) bool { return bytes.HasPrefix(rest, prefix) }) &&
			filter.atStart.Match(rest) {
			return true
		}
		index++
	}
	return false
}

// rawTextFS is a file system that gives the bytes of a file as they are stored, read into buffer unless it keeps them:
// they are not to be changed. It is false for a file that is larger than limit or cannot be read.
type rawTextFS interface {
	RawText(path string, buffer *[]byte, limit int64) ([]byte, bool)
}

// candidates are the files, in order, that git has to decide: those whose text can match and those not read here.
func (filter *textPrefilter) candidates(fileSystem rawTextFS, files []string) []string {
	kept := make([]bool, len(files))
	var next atomic.Int64
	var group parallel.Group
	for range min(runtime.GOMAXPROCS(0), maxPrefilterReader, len(files)) {
		group.Go(func() {
			var buffer []byte
			for index := int(next.Add(1)) - 1; index < len(files); index = int(next.Add(1)) - 1 {
				text, read := fileSystem.RawText(files[index], &buffer, maxPrefilterBytes)
				kept[index] = !read || filter.canMatch(text)
			}
		})
	}
	group.Wait()
	selected := []string{}
	for index, file := range files {
		if kept[index] {
			selected = append(selected, file)
		}
	}
	return selected
}
