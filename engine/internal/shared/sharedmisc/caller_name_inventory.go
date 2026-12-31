package sharedmisc

import (
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

const (
	identifierStart     = 1
	identifierCharacter = 2
)

// identifierClass classifies every byte once, because CallerNames reads the full text of every project file.
var identifierClass = func() (classes [256]uint8) {
	for character := range classes {
		switch {
		case character == '_' || character == '$' || character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z':
			classes[character] = identifierStart | identifierCharacter
		case character >= '0' && character <= '9':
			classes[character] = identifierCharacter
		}
	}
	return classes
}()

// isIdentifierCharacter is `[\w$]`.
func isIdentifierCharacter(character byte) bool {
	return identifierClass[character]&identifierCharacter != 0
}

func isIdentifierStart(character byte) bool {
	return identifierClass[character]&identifierStart != 0
}

// skipSpace returns the offset after the JavaScript white space (`\s`) that starts at `offset`.
func skipSpace(text string, offset int) int {
	for offset < len(text) {
		if text[offset] == ' ' {
			offset++
			continue
		}
		if text[offset] > ' ' && text[offset] < utf8.RuneSelf {
			break
		}
		character, size := utf8.DecodeRuneInString(text[offset:])
		if !jskit.IsWhitespace(character) {
			break
		}
		offset += size
	}
	return offset
}

// followsCallSyntax is the lookahead `(?=\s*(?:\?\.\s*)?[(<])` of CALL_NAME: `(`, `<` or the optional call `?.(`.
func followsCallSyntax(text string, offset int) bool {
	offset = skipSpace(text, offset)
	if offset+1 < len(text) && text[offset] == '?' && text[offset+1] == '.' {
		offset = skipSpace(text, offset+2)
	}
	return offset < len(text) && (text[offset] == '(' || text[offset] == '<')
}

// CallerNames collects distinct names in source order without parsing the file. RE2 has no
// lookbehind or lookahead, so the pattern `(?<![\w$])\d*([A-Za-z_$][\w$]*)(?=\s*(?:\?\.\s*)?[(<])` is scanned by hand:
// a match starts once per word, keeping any leading digits outside the captured name.
func CallerNames(fileName string, text string) *jskit.Set[string] {
	names := jskit.NewSet[string]()
	for start := 0; start < len(text); {
		if start > 0 && isIdentifierCharacter(text[start-1]) {
			start++
			continue
		}
		nameStart := start
		for nameStart < len(text) && text[nameStart] >= '0' && text[nameStart] <= '9' {
			nameStart++
		}
		if nameStart == len(text) || !isIdentifierStart(text[nameStart]) {
			start++
			continue
		}
		nameEnd := nameStart
		for nameEnd < len(text) && isIdentifierCharacter(text[nameEnd]) {
			nameEnd++
		}
		if followsCallSyntax(text, nameEnd) {
			names.Add(text[nameStart:nameEnd])
		}
		// Even a rejected word cannot contain another start after an identifier character.
		start = nameEnd
	}
	return names
}
