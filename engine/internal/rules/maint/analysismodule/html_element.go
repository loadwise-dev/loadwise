package analysismodule

import (
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// pageElement is one match of elementPattern; a comment or a doctype has no name.
type pageElement struct {
	closing    bool
	name       string
	attributes string
	end        int
}

// elementAt is `element.exec(text)` with lastIndex at start and the sticky flag; nil without a match there. Nearly all
// of a page is plain tags, which are read here: the regular expression engine takes longer to match them than the disk
// takes to read the page.
func elementAt(prepared func() *jsre.Input, text string, start int) *pageElement {
	if element, decided := plainTag(text, start); decided {
		return element
	}
	match := elementPattern.ExecInput(prepared(), start)
	if match == nil || match.Index != start {
		return nil
	}
	_, closing := match.Group(1)
	name, _ := match.Group(2)
	attributes, _ := match.Group(3)
	return &pageElement{closing: closing, name: name, attributes: attributes, end: match.End()}
}

// plainTag is the first branch of elementPattern, the only one that matches a `<` before a letter or a slash. It is
// not decided for the other branches and for a name that ends at a character outside ASCII, which may be a space or a
// letter to JavaScript.
func plainTag(text string, start int) (element *pageElement, decided bool) {
	nameStart := start + 1
	closing := nameStart < len(text) && text[nameStart] == '/'
	if closing {
		nameStart++
	}
	if nameStart >= len(text) || !isASCIILetter(text[nameStart]) {
		return nil, false
	}
	nameEnd := nameStart + 1
	for nameEnd < len(text) && isTagNameByte(text[nameEnd]) {
		nameEnd++
	}
	if nameEnd == len(text) {
		return nil, true
	}
	if text[nameEnd] >= utf8.RuneSelf {
		return nil, false
	}
	if strings.IndexByte("\t\n\v\f\r />", text[nameEnd]) < 0 {
		return nil, true
	}
	end := tagClose(text, nameEnd)
	if end < 0 {
		return nil, true
	}
	return &pageElement{closing: closing, name: text[nameStart:nameEnd], attributes: text[nameEnd:end], end: end + 1}, true
}

func isTagNameByte(character byte) bool {
	return isASCIILetter(character) || character >= '0' && character <= '9' || character == ':' || character == '-'
}

// tagClose is the offset of the `>` that ends the tag whose attributes start at from, or -1 when an unquoted `<`, an
// unclosed quote or the end of the text comes first.
func tagClose(text string, from int) int {
	for index := from; index < len(text); index++ {
		switch character := text[index]; character {
		case '>':
			return index
		case '<':
			return -1
		case '"', '\'':
			length := strings.IndexByte(text[index+1:], character)
			if length < 0 {
				return -1
			}
			index += 1 + length
		}
	}
	return -1
}

// plainRawTextEnd is the offset just past `</name\s*>` from offset, or the length of the text without one. It is not
// decided where a character outside ASCII could stand for a letter of the name or for a space.
func plainRawTextEnd(text string, name string, offset int) (end int, decided bool) {
	for index := offset; ; {
		next := strings.Index(text[index:], "</")
		if next < 0 {
			return len(text), true
		}
		nameStart := index + next + len("</")
		index = nameStart
		nameEnd := nameStart + matchingLetters(text[nameStart:], name)
		if nameEnd < nameStart+len(name) {
			if nameEnd < len(text) && text[nameEnd] >= utf8.RuneSelf {
				return 0, false
			}
			continue
		}
		for nameEnd < len(text) && strings.IndexByte("\t\n\v\f\r ", text[nameEnd]) >= 0 {
			nameEnd++
		}
		if nameEnd == len(text) {
			continue
		}
		if text[nameEnd] == '>' {
			return nameEnd + 1, true
		}
		if text[nameEnd] >= utf8.RuneSelf {
			return 0, false
		}
	}
}

// matchingLetters is how many leading characters of text are the letters of name, in either case.
func matchingLetters(text string, name string) int {
	for index := range len(name) {
		if index == len(text) || text[index]|0x20 != name[index] {
			return index
		}
	}
	return len(name)
}
