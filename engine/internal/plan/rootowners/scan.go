package rootowners

import (
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
)

// The scanners below match the root-owners.ts patterns with JavaScript semantics: `\s` is the Unicode whitespace
// set, multiline `^` follows any line terminator and `\b` knows ASCII word characters only. Every quantifier in those
// patterns is followed by a character it cannot consume, so a single forward pass decides each match.

func isSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return 0x2000 <= r && r <= 0x200a
}

func isWordByte(character byte) bool {
	return 'a' <= character && character <= 'z' || 'A' <= character && character <= 'Z' ||
		'0' <= character && character <= '9' || character == '_'
}

// skipSpace returns the end of the `\s*` run at index, or of `[^\S\n]*` without newlines.
func skipSpace(text string, index int, newlines bool) int {
	for index < len(text) {
		r, size := utf8.DecodeRuneInString(text[index:])
		if !isSpace(r) || !newlines && r == '\n' {
			break
		}
		index += size
	}
	return index
}

func wordStartsAt(text string, index int) bool { return index == 0 || !isWordByte(text[index-1]) }

func wordEndsAt(text string, index int) bool { return index == len(text) || !isWordByte(text[index]) }

// lineContents calls visit with each distinct index after the leading `[^\S\n]*`, as `^[^\S\n]*` with the m flag
// sees lines, until visit returns true.
func lineContents(text string, visit func(index int) bool) bool {
	for start := 0; ; {
		content := skipSpace(text, start, false)
		if visit(content) {
			return true
		}
		// CR and Unicode separators inside the skipped whitespace lead to the same content.
		start = nextLine(text, content)
		if start < 0 {
			return false
		}
	}
}

// nextLine returns the index after the first line terminator from index on, or -1.
func nextLine(text string, index int) int {
	for ; index < len(text); index++ {
		switch text[index] {
		case '\n', '\r':
			return index + 1
		case 0xe2: // U+2028 and U+2029 are E2 80 A8 and E2 80 A9.
			if index+2 < len(text) && text[index+1] == 0x80 && (text[index+2] == 0xa8 || text[index+2] == 0xa9) {
				return index + 3
			}
		}
	}
	return -1
}

// wordOccurrences calls visit with each index where word starts a word, until visit returns true.
func wordOccurrences(text, word string, visit func(index int) bool) bool {
	for offset := 0; ; {
		found := strings.Index(text[offset:], word)
		if found < 0 {
			return false
		}
		index := offset + found
		if wordStartsAt(text, index) && visit(index) {
			return true
		}
		offset = index + 1
	}
}

// A triple-slash reference, a global or module augmentation or a side-effect import of code (how packages such as test
// setups add globals; a stylesheet adds none) declares something every file of the program sees. declaresGlobals is
// globalDeclaration.test: /^[^\S\n]*\/\/\/\s*<reference\b|\bdeclare\s+(?:global|module|namespace)\b|
// ^[^\S\n]*import\s*['"](?![^'"]*\.(?:css|scss|sass|less|styl|pcss)['"])/m.
func declaresGlobals(text string) bool {
	return lineContents(text, func(index int) bool {
		line := text[index:]
		if strings.HasPrefix(line, "///") {
			reference := skipSpace(text, index+3, true)
			if strings.HasPrefix(text[reference:], "<reference") && wordEndsAt(text, reference+len("<reference")) {
				return true
			}
		}
		if !strings.HasPrefix(line, "import") {
			return false
		}
		quote := skipSpace(text, index+len("import"), true)
		return quote < len(text) && isQuote(text[quote]) && !importsStylesheet(text[quote+1:])
	}) || wordOccurrences(text, "declare", func(index int) bool {
		after := index + len("declare")
		name := skipSpace(text, after, true)
		if name == after {
			return false
		}
		for _, keyword := range []string{"global", "module", "namespace"} {
			if strings.HasPrefix(text[name:], keyword) && wordEndsAt(text, name+len(keyword)) {
				return true
			}
		}
		return false
	})
}

// importsStylesheet is the lookahead (?=[^'"]*\.(?:css|scss|sass|less|styl|pcss)['"]) after an import's quote.
func importsStylesheet(rest string) bool {
	end := strings.IndexAny(rest, `'"`)
	if end < 0 {
		return false
	}
	for _, extension := range []string{".css", ".scss", ".sass", ".less", ".styl", ".pcss"} {
		if strings.HasSuffix(rest[:end], extension) {
			return true
		}
	}
	return false
}

// hasModuleSyntax is moduleSyntax.test: /^[^\S\n]*(?:import|export)\b/m.
func hasModuleSyntax(text string) bool {
	return lineContents(text, func(index int) bool {
		line := text[index:]
		return (strings.HasPrefix(line, "import") || strings.HasPrefix(line, "export")) &&
			wordEndsAt(text, index+len("import"))
	})
}

// hasCommonJsSyntax is commonJsSyntax.test: /\brequire\s*\(|\bmodule\.exports\b|\bexports\.[\w$]+\s*=/.
func hasCommonJsSyntax(text string) bool {
	return wordOccurrences(text, "require", func(index int) bool {
		call := skipSpace(text, index+len("require"), true)
		return call < len(text) && text[call] == '('
	}) || wordOccurrences(text, "module.exports", func(index int) bool {
		return wordEndsAt(text, index+len("module.exports"))
	}) || wordOccurrences(text, "exports.", func(index int) bool {
		name := index + len("exports.")
		end := name
		for end < len(text) && (isWordByte(text[end]) || text[end] == '$') {
			end++
		}
		assignment := skipSpace(text, end, true)
		return end > name && assignment < len(text) && text[assignment] == '='
	})
}

// importedModules accepts bundler hints before the specifier inside import().
func importedModules(text string) []string {
	var specifiers []string
	var hints *scanner.Scanner
	for index := 0; index < len(text); {
		quote := importQuote(text, index)
		if quote < 0 {
			index++
			continue
		}
		quote = skipSpace(text, quote, true)
		for strings.HasPrefix(text[quote:], "/*") || strings.HasPrefix(text[quote:], "//") {
			// Only hinted calls need token boundaries. A marker in a string must
			// not consume a real import, and a hint can itself contain loader text.
			if hints == nil {
				hints = scanner.NewScanner()
				hints.SetText(text)
				hints.SetSkipTrivia(false)
			}
			for hints.TokenEnd() <= quote {
				hints.Scan()
			}
			// Keep looking for ordinary imports after an unterminated hint.
			if hints.TokenStart() != quote || hints.TokenEnd() == len(text) {
				break
			}
			quote = skipSpace(text, hints.TokenEnd(), true)
		}
		end, specifier := moduleLiteral(text, quote)
		if specifier != "" {
			specifiers = append(specifiers, specifier)
		}
		index = end
	}
	return specifiers
}

// importQuote finds the start of a specifier or a comment inside a loader call.
func importQuote(text string, index int) int {
	if !wordStartsAt(text, index) {
		return -1
	}
	rest := text[index:]
	var call int
	switch {
	case strings.HasPrefix(rest, "from"):
		quote := skipSpace(text, index+len("from"), true)
		if quote < len(text) && isQuote(text[quote]) {
			return quote
		}
		return -1
	case strings.HasPrefix(rest, "import"):
		call = skipSpace(text, index+len("import"), true)
		if call < len(text) && isQuote(text[call]) {
			return call
		}
	case strings.HasPrefix(rest, "require"):
		call = skipSpace(text, index+len("require"), true)
	default:
		return -1
	}
	if call == len(text) || text[call] != '(' {
		return -1
	}
	return call + 1
}

func moduleLiteral(text string, quote int) (int, string) {
	if quote == len(text) || !isQuote(text[quote]) {
		return quote, ""
	}
	end := strings.IndexAny(text[quote+1:], "'\"\n")
	if end <= 0 || text[quote+1+end] == '\n' {
		return quote, ""
	}
	return quote + 2 + end, text[quote+1 : quote+1+end]
}

func isQuote(character byte) bool { return character == '\'' || character == '"' }
