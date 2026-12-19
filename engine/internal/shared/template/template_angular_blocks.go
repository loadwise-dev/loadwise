// Port of lib/accessibility/template-angular-blocks.ts.
// Angular control-flow blocks (`@if`, `@switch`, `@for`, `@defer` and their branches) render one branch at a time, or
// not at all, so the element model marks the markup inside one as conditional, as it does for Svelte's `{#if}`.
package template

func isWordCharacter(character byte) bool {
	return character == '_' || (character >= '0' && character <= '9') || (character >= 'a' && character <= 'z') ||
		(character >= 'A' && character <= 'Z')
}

var angularBlockWords = map[string]bool{
	"if": true, "switch": true, "case": true, "default": true, "for": true, "empty": true, "defer": true,
	"placeholder": true, "loading": true, "error": true,
}

// blockOpenerEnd is `/@(?:if|else(?:\s+if)?|switch|case|default|for|empty|defer|placeholder|loading|error)\b/y` at
// `at`: the offset after the match, or -1. Every keyword ends in a word character, so `\b` means the keyword is the
// whole word that follows the `@`.
func blockOpenerEnd(text string, at int) int {
	if charAt(text, at) != '@' {
		return -1
	}
	wordEnd := at + 1
	for wordEnd < len(text) && isWordCharacter(text[wordEnd]) {
		wordEnd++
	}
	word := text[at+1 : wordEnd]
	if word == "else" {
		// `else\s+if\b`, which backtracks to a plain `else\b`.
		cursor := wordEnd
		for {
			isSpace, width := isJavaScriptSpace(text, cursor)
			if !isSpace {
				break
			}
			cursor += width
		}
		if cursor > wordEnd && cursor+2 <= len(text) && text[cursor:cursor+2] == "if" &&
			(cursor+2 == len(text) || !isWordCharacter(text[cursor+2])) {
			return cursor + 2
		}
		return wordEnd
	}
	if angularBlockWords[word] {
		return wordEnd
	}
	return -1
}

// precedingWordCharacter is `/[\w$.@]/.test(character)`: `name@if.dev` in text is an e-mail address, not a block.
func precedingWordCharacter(character byte) bool {
	return isWordCharacter(character) || character == '$' || character == '.' || character == '@'
}

// angularBlockTracker is AngularBlockTracker.
type angularBlockTracker struct {
	source *TemplateSource
	// openBraces has one entry per open brace: true when the brace opened a control-flow block, false for an ICU
	// message brace.
	openBraces         []bool
	conditionalDepth   int
	closingParentheses map[int]int
	scannedUntil       int
}

func newAngularBlockTracker(source *TemplateSource) *angularBlockTracker {
	return &angularBlockTracker{source: source, closingParentheses: map[int]int{}}
}

// conditionalBlockOpen is true while markup sits inside a control-flow block.
func (t *angularBlockTracker) conditionalBlockOpen() bool {
	return t.conditionalDepth > 0
}

// openBlock is the offset just after the `{` of a block opened at `at`, or -1 when `at` opens no block.
func (t *angularBlockTracker) openBlock(at int) int {
	text := t.source.Text
	if at > 0 && precedingWordCharacter(charAt(text, at-1)) {
		return -1
	}
	openerEnd := blockOpenerEnd(text, at)
	if openerEnd == -1 {
		return -1
	}
	cursor := t.skipWhitespace(openerEnd)
	if charAt(text, cursor) == '(' {
		cursor = t.skipWhitespace(t.closingParenthesis(cursor))
	}
	if cursor == -1 || cursor >= t.source.End || charAt(text, cursor) != '{' {
		return -1
	}
	t.openBraces = append(t.openBraces, true)
	t.conditionalDepth++
	return cursor + 1
}

// openBrace records a brace that opens no block, so its closing brace does not end the enclosing block.
func (t *angularBlockTracker) openBrace() {
	t.openBraces = append(t.openBraces, false)
}

func (t *angularBlockTracker) closeBrace() {
	if len(t.openBraces) == 0 {
		return
	}
	opened := t.openBraces[len(t.openBraces)-1]
	t.openBraces = t.openBraces[:len(t.openBraces)-1]
	if opened {
		t.conditionalDepth--
	}
}

func (t *angularBlockTracker) skipWhitespace(from int) int {
	if from == -1 {
		return -1
	}
	cursor := from
	for cursor < t.source.End && isWhitespace(charAt(t.source.Text, cursor)) {
		cursor++
	}
	return cursor
}

// closingParenthesis is the offset just after the `)` balancing the `(` at `open`, or -1 when the region does not
// close it.
func (t *angularBlockTracker) closingParenthesis(open int) int {
	if open >= t.scannedUntil {
		t.scannedUntil = angularConditionEnd(t.source.Text, open, t.source.End, t.closingParentheses)
	}
	if closing, ok := t.closingParentheses[open]; ok {
		return closing
	}
	return -1
}
