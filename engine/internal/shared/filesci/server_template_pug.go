// Port of lib/security/files/server-template-pug.ts.
package filesci

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Pug (and Jade) raw output for template-raw-html-binding: `!=` buffered code and `!{...}` interpolation.

// Control-flow and structure lines hold JavaScript or names, not template text.
var pugCodeKeyword = jsre.MustCompile(`^(?:append|block|case|default|doctype|each|else|extends|for|if|include|mixin|prepend|unless|when|while)\b`, "")

const attributesCall = "&attributes"

var trailingCarriageReturn = jsre.MustCompile(`\r$`, "")
var textBlockLine = jsre.MustCompile(`^\.\s*$`, "")
var bufferedCodeLine = jsre.MustCompile(`^!=[ \t]*(\S.*)$`, "")
var anyCodeLine = jsre.MustCompile(`^!?=`, "")
var codeBlockOwner = jsre.MustCompile(`^(?:-\s*$|:)`, "")

// Lines more indented than a comment, `-` code block, `:filter` or `tag.` block belong to it. Only buffered
// `//` comments and `tag.` text blocks interpolate (Pug's lexer turns interpolation off for `//-`, filters and code).
type blockOwner struct {
	indent             int
	readsInterpolation bool
}

type tagLine struct {
	outputs []RawOutput
	// Where the tag's line ends, after an attribute list that may run over several lines.
	end           int
	ownsTextBlock bool
}

// isWordCharacter is `\w`.
func isWordCharacter(character byte) bool {
	return character >= 'A' && character <= 'Z' || character >= 'a' && character <= 'z' || character >= '0' && character <= '9' || character == '_'
}

// The index of the `}` (or `)`) that closes a bracket opened just before `start`, skipping quoted strings.
func closingBracket(text string, start int, open byte, close byte) int {
	depth := 1
	index := start
	for index < len(text) {
		character := text[index]
		if character == '"' || character == '\'' || character == '`' {
			index = closingQuote(text, index)
		} else if character == open {
			depth++
		} else if character == close {
			depth--
			if depth == 0 {
				return index
			}
		}
		if index < 0 {
			return -1
		}
		index++
	}
	return -1
}

// Each `!{` is read once, from after the previous interpolation; an unclosed one ends the line, as Pug
// itself rejects it.
func pugInterpolations(rest string, restStart int) []RawOutput {
	outputs := []RawOutput{}
	cursor := 0
	for cursor < len(rest) {
		marker := indexFrom(rest, "!{", cursor)
		if marker < 0 {
			break
		}
		cursor = marker + 2
		if marker > 0 && rest[marker-1] == '\\' {
			continue
		}
		close := closingBracket(rest, cursor, '{', '}')
		if close < 0 {
			break
		}
		outputs = append(outputs, RawOutput{Offset: restStart + marker, Expression: jskit.Trim(rest[cursor:close])})
		cursor = close + 1
	}
	return outputs
}

func lineEnd(text string, from int) int {
	newline := indexByteFrom(text, '\n', from)
	if newline < 0 {
		return len(text)
	}
	return newline
}

// pugTagNameLength is the length of the match of `/(?:[A-Za-z](?:[\w:-]*\w)?)?/y` at `start`: Pug's lexer reads a tag
// name as `\w(?:[-:\w]*\w)?`, so `li: a` is block expansion, not a tag named `li:`.
func pugTagNameLength(text string, start int) int {
	if start >= len(text) || !(text[start] >= 'A' && text[start] <= 'Z' || text[start] >= 'a' && text[start] <= 'z') {
		return 0
	}
	length := 1
	lastWord := 0
	for offset := start + 1; offset < len(text); offset++ {
		character := text[offset]
		if isWordCharacter(character) {
			lastWord = offset - start
		} else if character != ':' && character != '-' {
			break
		}
	}
	if lastWord > 0 {
		length = lastWord + 1
	}
	return length
}

// pugClassOrIdLength is the length of the match of `/(?:[.#][\w-]+)+/y` at `start`, 0 for no match.
func pugClassOrIdLength(text string, start int) int {
	position := start
	for position < len(text) && (text[position] == '.' || text[position] == '#') {
		end := position + 1
		for end < len(text) && (isWordCharacter(text[end]) || text[end] == '-') {
			end++
		}
		if end == position+1 {
			break
		}
		position = end
	}
	return position - start
}

// blockExpansionEnd is `blockExpansion` (`/:[ \t]+/y`) at `start`: the index after the match, or -1.
func blockExpansionEnd(text string, start int) int {
	if start >= len(text) || text[start] != ':' {
		return -1
	}
	end := start + 1
	for end < len(text) && (text[end] == ' ' || text[end] == '\t') {
		end++
	}
	if end == start+1 {
		return -1
	}
	return end
}

// The end of the tag name, classes, ids and `(...)` attribute lists starting at `start`; -1 when an
// attribute list never closes, which Pug rejects.
func tagPrefixEnd(text string, start int) int {
	position := start + pugTagNameLength(text, start)
	for {
		if classOrId := pugClassOrIdLength(text, position); classOrId > 0 {
			position += classOrId
		} else if (position < len(text) && text[position] == '(') || strings.HasPrefix(text[position:], attributesCall+"(") {
			open := indexByteFrom(text, '(', position)
			close := closingBracket(text, open+1, '(', ')')
			if close < 0 {
				return -1
			}
			position = close + 1
		} else {
			return position
		}
	}
}

// One tag line: `tag!= code`, `tag text !{...}`, `tag: nested` block expansion or a `tag.` text block. The second
// result is false where the TS returns undefined.
func pugTagLine(text string, start int) (tagLine, bool) {
	segmentStart := start
	var prefixEnd int
	for {
		prefixEnd = tagPrefixEnd(text, segmentStart)
		if prefixEnd < 0 {
			return tagLine{}, false
		}
		expansionEnd := blockExpansionEnd(text, prefixEnd)
		if prefixEnd == segmentStart || expansionEnd < 0 {
			break
		}
		segmentStart = expansionEnd
	}
	end := lineEnd(text, prefixEnd)
	rest := trailingCarriageReturn.Replace(text[prefixEnd:end], func(*jsre.Match) string { return "" })
	if textBlockLine.Test(rest) {
		return tagLine{outputs: []RawOutput{}, end: end, ownsTextBlock: true}, true
	}
	if bufferedCode := bufferedCodeLine.Exec(rest); bufferedCode != nil {
		return tagLine{outputs: []RawOutput{{Offset: prefixEnd, Expression: jskit.Trim(bufferedCode.Groups[1])}}, end: end}, true
	}
	if anyCodeLine.Test(rest) {
		return tagLine{outputs: []RawOutput{}, end: end}, true
	}
	return tagLine{outputs: pugInterpolations(rest, prefixEnd), end: end}, true
}

func ownerOfBlock(content string, indent int) *blockOwner {
	if strings.HasPrefix(content, "//") {
		return &blockOwner{indent: indent, readsInterpolation: !strings.HasPrefix(content, "//-")}
	}
	if codeBlockOwner.Test(content) {
		return &blockOwner{indent: indent}
	}
	return nil
}

// readPug is readPug of the TS file.
func readPug(text string) []RawOutput {
	outputs := []RawOutput{}
	var owner *blockOwner
	// Lines an attribute list already consumed are not read again.
	resumeAt := 0
	for lineStart := 0; lineStart < len(text); {
		end := lineEnd(text, lineStart)
		line := trailingCarriageReturn.Replace(text[lineStart:end], func(*jsre.Match) string { return "" })
		content := jskit.TrimStart(line)
		// The indent is measured in UTF-16 units, as the TS does; the offset of the content in bytes.
		indent := tsx.UTF16Len(line) - tsx.UTF16Len(content)
		contentStart := lineStart + (len(line) - len(content))
		lineStart = end + 1
		if jskit.Trim(content) == "" || contentStart < resumeAt {
			continue
		}
		if owner != nil && indent > owner.indent {
			if owner.readsInterpolation {
				outputs = append(outputs, pugInterpolations(content, contentStart)...)
			}
			continue
		}
		owner = ownerOfBlock(content, indent)
		if owner != nil || strings.HasPrefix(content, "-") || pugCodeKeyword.Test(content) {
			continue
		}
		tag, parsed := pugTagLine(text, contentStart)
		if !parsed {
			break
		}
		outputs = append(outputs, tag.outputs...)
		resumeAt = tag.end
		if tag.ownsTextBlock {
			owner = &blockOwner{indent: indent, readsInterpolation: true}
		}
	}
	return outputs
}
