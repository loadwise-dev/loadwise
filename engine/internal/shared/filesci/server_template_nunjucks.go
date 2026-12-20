// Port of lib/security/files/server-template-nunjucks.ts.
package filesci

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// Nunjucks tag and comment lexing shared by raw-output checks and benchmark marker discovery.

var nunjucksLiteralBlock = jsre.MustCompile(`^-?\s*(raw|verbatim)\s*-?$`, "")

// The end tags of the two literal blocks: `new RegExp(String.raw`\{%-?\s*end${literalBlock}\s*-?%\}`, 'g')`.
var nunjucksEndTags = map[string]*jsre.Regexp{
	"raw":      jsre.MustCompile(`\{%-?\s*endraw\s*-?%\}`, "g"),
	"verbatim": jsre.MustCompile(`\{%-?\s*endverbatim\s*-?%\}`, "g"),
}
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
	end := nunjucksEndTags[literalBlock].ExecFrom(text, close+2)
	if end != nil {
		return end.Index + len(end.Groups[0])
	}
	return -1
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
			comment := text[open:open+2] == "{#"
			var end int
			if comment {
				end = indexFrom(text, "#}", bodyStart)
			} else {
				end = nunjucksStatementEnd(text, bodyStart)
			}
			if end < 0 {
				if onIncomplete != nil {
					onIncomplete(open)
				}
				break
			}
			resume := end
			if comment {
				resume = end + 2
				if onComment != nil {
					onComment(open, resume)
				}
			}
			position = resume
			continue
		}
		close := unquotedIndexOf(text, "}}", bodyStart, defaultQuotes)
		if close < 0 {
			if onIncomplete != nil {
				onIncomplete(open)
			}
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
