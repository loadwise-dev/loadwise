// Port of lib/shared/analysis/caller-name-inventory.ts.
package sharedmisc

import (
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// WithCallNameInventory mirrors the TypeScript wrapper. The Go caller graph keeps its inventory on the scan.
func WithCallNameInventory[Result any](scan func() Result) Result {
	return scan()
}

// isIdentifierCharacter is `[\w$]`.
func isIdentifierCharacter(character byte) bool {
	return character == '_' || character == '$' || character >= '0' && character <= '9' ||
		character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
}

func isIdentifierStart(character byte) bool {
	return character == '_' || character == '$' || character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
}

// skipSpace returns the offset after the JavaScript white space (`\s`) that starts at `offset`.
func skipSpace(text string, offset int) int {
	for offset < len(text) {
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
