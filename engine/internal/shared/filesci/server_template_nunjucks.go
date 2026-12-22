package filesci

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// Nunjucks tag and comment lexing shared by raw-output checks and benchmark marker discovery.

var nunjucksLiteralBlock = jsre.MustCompile(`^-?\s*(raw|verbatim)\s*-?$`, "")

var safeFilterPattern = jsre.MustCompile(`\|\s*safe\b`, "")
var leadingDash = jsre.MustCompile(`^-`, "")
var trailingDash = jsre.MustCompile(`-$`, "")

// nextNunjucksTagStart is `nunjucksTagStart.exec(text)` for `/\{[{%#]/g` from `from`: the index of the next tag opener,
// or -1.
func nextNunjucksTagStart(text string, from int) int {
	for position := indexByteFrom(text, '{', from); position >= 0; position = indexByteFrom(text, '{', position+1) {
		if position+1 < len(text) && strings.IndexByte("{%#", text[position+1]) >= 0 {
			return position
		}
	}
	return -1
}

// literalBlockEnd is where the first `/\{%-?\s*end<literalBlock>\s*-?%\}/g` at or after `from` ends, or -1. It reads forward
// from `from`: a pattern match would convert the whole text again for each of the file's blocks.
func literalBlockEnd(text string, literalBlock string, from int) int {
	for open := indexFrom(text, "{%", from); open >= 0; open = indexFrom(text, "{%", open+1) {
		rest := jskit.TrimStart(strings.TrimPrefix(text[open+2:], "-"))
		rest, isEndTag := strings.CutPrefix(rest, "end"+literalBlock)
		if !isEndTag {
			continue
		}
		if rest, closed := strings.CutPrefix(strings.TrimPrefix(jskit.TrimStart(rest), "-"), "%}"); closed {
			return len(text) - len(rest)
		}
	}
	return -1
}

// The end of a `{% %}` statement, or of the `{% raw %}`/`{% verbatim %}` block it opens; -1 when it never closes.
func nunjucksStatementEnd(text string, bodyStart int) int {
	close := unquotedIndexOf(text, "%}", bodyStart, defaultQuotes)
	if close < 0 {
		return -1
	}
	literalBlock, isLiteralBlock := "", false
	if match := nunjucksLiteralBlock.Exec(text[bodyStart:close]); match != nil {
		literalBlock, isLiteralBlock = match.Group(1)
	}
	if !isLiteralBlock || literalBlock == "" {
		return close + 2
	}
	return literalBlockEnd(text, literalBlock, close+2)
}

// One forward pass over `{{ }}` output, `{% %}` statements and `{# #}` comments, as Nunjucks' lexer reads
// them: a tag-shaped string inside a statement or comment is not output, and `}}` in a quoted string does
// not end a tag.
func readNunjucks(text string, onComment TemplateComment, onIncomplete IncompleteTemplate) []RawOutput {
	outputs := []RawOutput{}
	position := 0
	for {
		open := nextNunjucksTagStart(text, position)
		if open < 0 {
			break
		}
		bodyStart := open + 2
		if text[open:open+2] != "{{" {
			resume := nunjucksSkippedTagEnd(text, open, onComment)
			if resume < 0 {
				reportIncomplete(onIncomplete, open)
				break
			}
			position = resume
			continue
		}
		close := unquotedIndexOf(text, "}}", bodyStart, defaultQuotes)
		if close < 0 {
			reportIncomplete(onIncomplete, open)
			break
		}
		position = close + 2
		body := trailingDash.Replace(leadingDash.Replace(text[bodyStart:close], func(*jsre.Match) string { return "" }), func(*jsre.Match) string { return "" })
		if safeFilter := safeFilterPattern.Exec(withoutStrings(body)); safeFilter != nil {
			outputs = append(outputs, RawOutput{Offset: open, Expression: jskit.Trim(body[:safeFilter.Index])})
		}
	}
	return outputs
}

// nunjucksSkippedTagEnd is where reading resumes after the `{% %}` statement or `{# #}` comment at open, or negative
// when it never ends. A comment is reported to onComment.
func nunjucksSkippedTagEnd(text string, open int, onComment TemplateComment) int {
	bodyStart := open + 2
	if text[open:open+2] != "{#" {
		return nunjucksStatementEnd(text, bodyStart)
	}
	end := indexFrom(text, "#}", bodyStart)
	if end < 0 {
		return -1
	}
	resume := end + 2
	if onComment != nil {
		onComment(open, resume)
	}
	return resume
}

func reportIncomplete(onIncomplete IncompleteTemplate, open int) {
	if onIncomplete != nil {
		onIncomplete(open)
	}
}
