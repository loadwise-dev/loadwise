// Port of lib/shared/analysis/caller-name-inventory.ts.
package sharedmisc

import (
	"unicode/utf8"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
)

// WithCallNameInventory runs `scan` with a fresh per-file inventory of call names. The inventory only shares text
// matches between programs; the names depend on the text alone, so the scan runs without one.
// TODO(F-scan-program): the TypeScript keeps a module-level map for the duration of `scan`; programs run on parallel
// goroutines here, so a package-level map would be a data race. A scan-level memo needs a context.
func WithCallNameInventory[Result any](scan func() Result) Result {
	return scan()
}

// CallerNames is a text scan, so a sibling file can be matched without parsing it. `fileName` and `text` are the two
// members the TS picks from a SourceFile.
func CallerNames(fileName string, text string) *jskit.Set[string] {
	names := jskit.NewSet[string]()
	for _, name := range callNames(text) {
		names.Add(name)
	}
	return names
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

// callNames lists, in match order, every `name(`, `name<T>(` and `name?.(` of the text, with repeats. RE2 has no
// lookbehind or lookahead, so the pattern `(?<![\w$])\d*([A-Za-z_$][\w$]*)(?=\s*(?:\?\.\s*)?[(<])` is scanned by hand:
// a match starts once per word, keeping any leading digits outside the captured name.
func callNames(text string) []string {
	var names []string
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
		names = append(names, text[nameStart:nameEnd])
		start = nameEnd
	}
	return names
}
