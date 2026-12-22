// Finds the tags of component markup in time that grows with the text: a pattern tried at every `<` of markup without
// the closing `>` or `v-for` it needs reads the rest of the text each time.
package frontendseo

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

func isASCIILetter(character byte) bool {
	return character|0x20 >= 'a' && character|0x20 <= 'z'
}

// isWordByte is `\w` without the u flag.
func isWordByte(character byte) bool {
	return isASCIILetter(character) || character >= '0' && character <= '9' || character == '_'
}

// vForTags finds the matches of vForTag.
type vForTags struct {
	markup string
	input  *jsre.Input
	// attributes are where a `v-for` attribute a tag can end after begins, in order.
	attributes []int
}

func newVForTags(markup string) *vForTags {
	return &vForTags{markup: markup, input: jsre.NewInput(markup), attributes: vForAttributeStarts(markup)}
}

func vForAttributeStarts(markup string) []int {
	lastClose := strings.LastIndexByte(markup, '>')
	var starts []int
	for from := 0; ; {
		found := strings.Index(markup[from:], "v-for")
		if found == -1 {
			return starts
		}
		start := from + found
		from = start + 1
		if start > 0 && isWordByte(markup[start-1]) {
			continue
		}
		rest, assigned := strings.CutPrefix(jskit.TrimStart(markup[start+len("v-for"):]), "=")
		rest = jskit.TrimStart(rest)
		if !assigned || rest == "" || rest[0] != '"' && rest[0] != '\'' {
			continue
		}
		valueStart := len(markup) - len(rest) + 1
		if length := strings.IndexByte(markup[valueStart:], rest[0]); length != -1 && lastClose > valueStart+length {
			starts = append(starts, start)
		}
	}
}

// next is vForTag.exec with lastIndex at cursor.
func (tags *vForTags) next(cursor int) *jsre.Match {
	closing := -1
	for from := cursor; ; {
		found := strings.IndexByte(tags.markup[from:], '<')
		if found == -1 {
			return nil
		}
		open := from + found
		from = open + 1
		if from >= len(tags.markup) || !isASCIILetter(tags.markup[from]) {
			continue
		}
		// The attribute follows the tag name, which has at least one character, before the tag closes.
		index, _ := slices.BinarySearch(tags.attributes, open+2)
		if index == len(tags.attributes) {
			return nil
		}
		if closing <= open {
			closing = from + strings.IndexByte(tags.markup[from:], '>')
		}
		if tags.attributes[index] <= closing {
			return vForTag.ExecInput(tags.input, open)
		}
	}
}

// closingTags finds where an element ends; the tags of each name are read once.
type closingTags struct {
	input  *jsre.Input
	byName map[string]*namedTags
}

// namedTags are the opening and closing tags of one name, in order.
type namedTags struct {
	starts, ends []int
	// depths[i] is how many elements are open before tag i.
	depths []int
	// closers lists by depth the closing tags that leave that many elements open.
	closers map[int][]int
}

func newClosingTags(markup string) *closingTags {
	// No tag can end past the last `>`, and the pattern would read to the end from every `<` after it.
	return &closingTags{input: jsre.NewInput(markup[:strings.LastIndexByte(markup, '>')+1]), byName: map[string]*namedTags{}}
}

func readNamedTags(input *jsre.Input, name string) *namedTags {
	pattern := jsre.MustCompile(`<(\/?)`+name+`\b[^>]*>`, "gi")
	tags := &namedTags{closers: map[int][]int{}}
	depth := 0
	for token := pattern.ExecInput(input, 0); token != nil; token = pattern.ExecInput(input, token.End()) {
		tags.depths = append(tags.depths, depth)
		if token.Groups[1] != "" {
			depth--
			tags.closers[depth] = append(tags.closers[depth], len(tags.starts))
		} else if !strings.HasSuffix(token.Groups[0], "/>") {
			depth++
		}
		tags.starts, tags.ends = append(tags.starts, token.Index), append(tags.ends, token.End())
	}
	return tags
}

// end is the offset just past the tag that closes the element open at from, or from when it never closes.
func (closings *closingTags) end(name string, from int) int {
	tags := closings.byName[name]
	if tags == nil {
		tags = readNamedTags(closings.input, name)
		closings.byName[name] = tags
	}
	first, _ := slices.BinarySearch(tags.starts, from)
	if first == len(tags.starts) {
		return from
	}
	closers := tags.closers[tags.depths[first]-1]
	index, _ := slices.BinarySearch(closers, first)
	if index == len(closers) {
		return from
	}
	return tags.ends[closers[index]]
}
