// Port of lib/security/files/server-template-handlebars.ts.
package filesci

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// Handlebars raw output for template-raw-html-binding: `{{{value}}}` and `{{& value}}`.

var simpleRawBlockName = jsre.MustCompile(`^\s*([\w$-]+)(?=\s|$)`, "")
var leadingTilde = jsre.MustCompile(`^~`, "")
var trailingTilde = jsre.MustCompile(`~$`, "")

func isEscaped(text string, open int) bool {
	backslashes := 0
	for open-1-backslashes >= 0 && text[open-1-backslashes] == '\\' {
		backslashes++
	}
	return backslashes%2 == 1
}

// indexFrom is text.indexOf(search, from).
func indexFrom(text string, search string, from int) int {
	if from > len(text) {
		return -1
	}
	found := strings.Index(text[from:], search)
	if found == -1 {
		return -1
	}
	return from + found
}

// longCommentEndFrom is regexEnd(longCommentEnd, text, from) for `/--~?\}\}/g`.
func longCommentEndFrom(text string, from int) int {
	for position := indexFrom(text, "--", from); position >= 0; position = indexFrom(text, "--", position+1) {
		rest := position + 2
		if rest < len(text) && text[rest] == '~' && strings.HasPrefix(text[rest+1:], "}}") {
			return rest + 3
		}
		if strings.HasPrefix(text[rest:], "}}") {
			return rest + 2
		}
	}
	return -1
}

// tripleStashEndAt is regexEnd(tripleStashEnd, text, at) for the sticky `/\}~?\}\}/y`: the end of the match that
// starts exactly at `at`, or -1.
func tripleStashEndAt(text string, at int) int {
	if at >= len(text) || text[at] != '}' {
		return -1
	}
	rest := at + 1
	if rest < len(text) && text[rest] == '~' {
		rest++
	}
	if strings.HasPrefix(text[rest:], "}}") {
		return rest + 2
	}
	return -1
}

func endAfter(text string, closer string, from int) int {
	close := indexFrom(text, closer, from)
	if close < 0 {
		return -1
	}
	return close + len(closer)
}

// rawBlockMarker is a `{{{{name}}}}` opener, or a `{{{{/name}}}}` closer with its name.
type rawBlockMarker struct {
	end     int
	name    string
	closing bool
}

// nextRawBlockMarker is the first match of `/\{\{\{\{(?:\/([^{}\s]+)\}\}\}\}|(?!\/))/g` at or after `from`, or nil. A block
// usually ends at its first closer, so the markers are read one at a time: collecting every marker up to the end of the
// file for each block is quadratic.
func nextRawBlockMarker(text string, from int) *rawBlockMarker {
	for start := indexFrom(text, "{{{{", from); start >= 0; start = indexFrom(text, "{{{{", start+1) {
		nameStart := start + 4
		if !strings.HasPrefix(text[nameStart:], "/") {
			return &rawBlockMarker{end: nameStart}
		}
		nameStart++
		length := strings.IndexFunc(text[nameStart:], func(character rune) bool {
			return character == '{' || character == '}' || jskit.IsWhitespace(character)
		})
		if length > 0 && strings.HasPrefix(text[nameStart+length:], "}}}}") {
			return &rawBlockMarker{end: nameStart + length + 4, name: text[nameStart : nameStart+length], closing: true}
		}
	}
	return nil
}

// The end of a `{{{{name}}}}` raw block, whose content Handlebars copies verbatim up to `{{{{/name}}}}`.
func rawBlockTagEnd(text string, open int) int {
	header := unquotedIndexOf(text, "}}}}", open+4, defaultQuotes)
	if header < 0 {
		return -1
	}

	name, hasName := "", false
	if match := simpleRawBlockName.Exec(text[open+4 : header]); match != nil {
		name, hasName = match.Group(1)
	}
	depth := 1
	for marker := nextRawBlockMarker(text, header+4); marker != nil; marker = nextRawBlockMarker(text, marker.end) {
		if !marker.closing {
			depth++
			continue
		}
		depth--
		if depth == 0 {
			// Handlebars checks the outer name and treats inner raw delimiters as literal content.
			if !hasName || name == marker.name {
				return marker.end
			}
			return -1
		}
	}
	return -1
}

// The `}` that starts a `}}}` (or `}~}}`) closer outside quoted helper arguments.
func tripleStashClose(text string, from int) int {
	for close := unquotedIndexOf(text, "}", from, defaultQuotes); close >= 0; close = unquotedIndexOf(text, "}", close+1, defaultQuotes) {
		if tripleStashEndAt(text, close) >= 0 {
			return close
		}
	}
	return -1
}

func outputExpression(body string) string {
	return jskit.Trim(trailingTilde.Replace(leadingTilde.Replace(body, func(*jsre.Match) string { return "" }), func(*jsre.Match) string { return "" }))
}

// Reads the tag at `open`, adds it to `outputs` when it is raw, and returns where scanning resumes (-1 at a
// tag that never closes, which Handlebars rejects). The outputs come back as the first result.
func readTag(text string, open int, outputs []RawOutput, onComment TemplateComment) ([]RawOutput, int) {
	// `\{{` makes the text up to the next `{{` literal.
	if isEscaped(text, open) {
		return outputs, open + 2
	}
	if strings.HasPrefix(text[open:], "{{{{") {
		return outputs, rawBlockTagEnd(text, open)
	}
	// `/\{\{~?([!{&]?)/y` at `open`, where the text starts with `{{`.
	bodyStart := open + 2
	if bodyStart < len(text) && text[bodyStart] == '~' {
		bodyStart++
	}
	kind := ""
	if bodyStart < len(text) && strings.IndexByte("!{&", text[bodyStart]) >= 0 {
		kind = text[bodyStart : bodyStart+1]
		bodyStart++
	}
	if kind == "!" {
		var end int
		if strings.HasPrefix(text[bodyStart:], "--") {
			end = longCommentEndFrom(text, bodyStart)
		} else {
			end = endAfter(text, "}}", bodyStart)
		}
		if end >= 0 && onComment != nil {
			onComment(open, end)
		}
		return outputs, end
	}
	if kind == "{" {
		close := tripleStashClose(text, bodyStart)
		if close < 0 {
			return outputs, -1
		}
		outputs = append(outputs, RawOutput{Offset: open, Expression: outputExpression(text[bodyStart:close])})
		return outputs, tripleStashEndAt(text, close)
	}
	close := unquotedIndexOf(text, "}}", bodyStart, defaultQuotes)
	if close >= 0 && kind == "&" {
		outputs = append(outputs, RawOutput{Offset: open, Expression: outputExpression(text[bodyStart:close])})
	}
	if close < 0 {
		return outputs, -1
	}
	return outputs, close + 2
}

// One forward pass, the way Handlebars' lexer reads: a comment or raw block hides any tag-shaped text inside
// it, and a quoted helper argument may hold braces without closing its tag.
func readHandlebars(text string, onComment TemplateComment, onIncomplete IncompleteTemplate) []RawOutput {
	outputs := []RawOutput{}
	for open := strings.Index(text, "{{"); open >= 0; {
		var resume int
		outputs, resume = readTag(text, open, outputs, onComment)
		if resume < 0 {
			if onIncomplete != nil {
				onIncomplete(open)
			}
			break
		}
		open = indexFrom(text, "{{", resume)
	}
	return outputs
}
