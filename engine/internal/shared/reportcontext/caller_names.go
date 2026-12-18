package reportcontext

import (
	"unicode/utf8"
)

// isIdentifierCharacter is `[\w$]`.
func isIdentifierCharacter(character byte) bool {
	return character == '_' || character == '$' || character >= '0' && character <= '9' ||
		character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
}

func isIdentifierStart(character byte) bool {
	return character == '_' || character == '$' || character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
}

// skipSpace returns the offset after the JavaScript white space that starts at `offset`.
func skipSpace(text string, offset int) int {
	for offset < len(text) {
		character, size := utf8.DecodeRuneInString(text[offset:])
		if !isJavaScriptSpace(character) {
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

// callNames is callerNames of lib/shared/analysis/caller-name-inventory.ts: every `name(`, `name<T>(` and `name?.(` of
// the text, found without parsing it. RE2 has no lookbehind or lookahead, so the pattern
// `(?<![\w$])\d*([A-Za-z_$][\w$]*)(?=\s*(?:\?\.\s*)?[(<])` is scanned by hand: a match starts once per word, keeping
// any leading digits outside the captured name.
func callNames(text string) map[string]bool {
	names := map[string]bool{}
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
		if !followsCallSyntax(text, nameEnd) {
			start++
			continue
		}
		names[text[nameStart:nameEnd]] = true
		start = nameEnd
	}
	return names
}
