package markupscan

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var eachIdentifier = regexp.MustCompile(`^[$A-Z_a-z][$\w]*`)
var blockMarker = regexp.MustCompile(`^([#:/])(\w+)`)
var componentTag = regexp.MustCompile(`^(?:[A-Z]|[$\w]+\.|svelte:(?:component|self)$)`)
var stateDirective = regexp.MustCompile(`^(?:(?:transition|in|out):|bind:(?:value|checked|group|files|open|indeterminate|innerHTML|innerText|textContent)$)`)

type eachBlock struct {
	content                   string
	start, bodyStart, bodyEnd int
}

// expressionEnd returns the offset just past the bracket or quote that closes the one at start, -1 when it never closes
// or the brackets do not pair up. It works on bytes: every character it compares is ASCII, so no UTF-16 conversion is
// needed.
func expressionEnd(text string, start int) int {
	var expected []byte
	var quote byte
	for index := start; index < len(text); index++ {
		character := text[index]
		switch {
		case quote != 0 && character == '\\':
			index++
		case quote != 0 && character == quote:
			quote = 0
			if len(expected) == 0 {
				return index + 1
			}
		case quote != 0:
		case character == '"' || character == '\'' || character == '`':
			quote = character
		case character == '(':
			expected = append(expected, ')')
		case character == '[':
			expected = append(expected, ']')
		case character == '{':
			expected = append(expected, '}')
		case character == ')' || character == ']' || character == '}':
			if len(expected) == 0 || expected[len(expected)-1] != character {
				return -1
			}
			expected = expected[:len(expected)-1]
			if len(expected) == 0 {
				return index + 1
			}
		}
	}
	return -1
}

// Only the last top-level " as " separates the list from its bindings.
func eachBindings(body string) (list, bindings string) {
	for index := 0; index < len(body); {
		if strings.IndexByte("([{'\"`", body[index]) >= 0 {
			index = expressionEnd(body, index)
			if index < 0 {
				return "", ""
			}
			continue
		}
		character, width := utf8.DecodeRuneInString(body[index:])
		if jskit.IsWhitespace(character) && strings.HasPrefix(body[index+width:], "as") {
			rest := body[index+width+len("as"):]
			if trimmed := jskit.TrimStart(rest); trimmed != rest {
				list, bindings = jskit.Trim(body[:index]), trimmed
			}
		}
		index += width
	}
	return list, bindings
}

func eachFinding(content, file string, line, column int) *rule.Finding {
	raw := strings.TrimPrefix(content, "#each")
	body := jskit.TrimStart(raw)
	if raw == body {
		return nil
	}
	list, rest := eachBindings(body)
	if rest == "" || collections.IsFixedList(list) {
		return nil
	}
	itemEnd := len(eachIdentifier.FindString(rest))
	if rest[0] == '{' || rest[0] == '[' {
		itemEnd = expressionEnd(rest, 0)
	}
	if itemEnd <= 0 || collections.IsUnusedAlias(rest[:itemEnd]) {
		return nil
	}
	rest = jskit.TrimStart(rest[itemEnd:])
	index := ""
	if strings.HasPrefix(rest, ",") {
		rest = jskit.TrimStart(rest[1:])
		index = eachIdentifier.FindString(rest)
		if index == "" {
			return nil
		}
		rest = jskit.TrimStart(rest[len(index):])
	}
	if rest == "" {
		return rule.NewFinding(file, line, column, "svelte-each-missing-key", "This `{#each}` block has no key, so when items are inserted, removed or reordered Svelte updates the rows in place: form input, bound values and transitions stay with the position instead of the item. Key it by a stable identifier, as in `{#each items as item (item.id)}`.")
	}
	if index == "" || rest[0] != '(' {
		return nil
	}
	end := expressionEnd(rest, 0)
	if end < 0 || jskit.Trim(rest[end:]) != "" || jskit.Trim(rest[1:end-1]) != index {
		return nil
	}
	return rule.NewFinding(file, line, column, "svelte-index-as-key", fmt.Sprintf("This `{#each}` block is keyed by its index `%s`, which ties each row to its position, the same as no key: when items are inserted, removed or reordered, form input, bound values and transitions stay with the position instead of the item. Key it by a stable identifier from the item, such as `(item.id)`.", index))
}

func eachBlocks(tags []template.SvelteTag, textEnd int) []*eachBlock {
	type frame struct {
		name  string
		block *eachBlock
	}
	var blocks []*eachBlock
	var stack []frame
	for _, tag := range tags {
		marker := blockMarker.FindStringSubmatch(tag.Content)
		if marker == nil {
			continue
		}
		prefix, name := marker[1], marker[2]
		if prefix == "#" {
			entry := frame{name: name}
			if name == "each" {
				entry.block = &eachBlock{content: tag.Content, start: tag.Start, bodyStart: tag.End, bodyEnd: textEnd}
				blocks = append(blocks, entry.block)
			}
			stack = append(stack, entry)
			continue
		}
		if len(stack) == 0 {
			continue
		}
		top := stack[len(stack)-1]
		if prefix == "/" {
			if top.name != name {
				continue
			}
			stack = stack[:len(stack)-1]
		}
		if top.block != nil {
			top.block.bodyEnd = min(top.block.bodyEnd, tag.Start)
		}
	}
	return blocks
}

func attributeEnd(text string, start int) int {
	index := len(text) - len(jskit.TrimStart(text[start:]))
	var quote byte
	if index < len(text) && (text[index] == '"' || text[index] == '\'') {
		quote = text[index]
		index++
	}
	for index < len(text) {
		character, width := utf8.DecodeRuneInString(text[index:])
		if quote != 0 && text[index] == quote {
			return index + 1
		}
		if quote == 0 && (jskit.IsWhitespace(character) || character == '>' || strings.HasPrefix(text[index:], "/>")) {
			return index
		}
		if character == '{' {
			index = expressionEnd(text, index)
			if index < 0 {
				return -1
			}
		} else {
			index += width
		}
	}
	return -1
}

// Inspect raw directives because normalized attributes lose Svelte's bind: prefix.
func holdsRowState(tag string, text string, offset int) bool {
	if collections.IsFormControl(tag) {
		return true
	}
	component := componentTag.MatchString(tag)
	index := offset + 1
	for index < len(text) {
		character, width := utf8.DecodeRuneInString(text[index:])
		if jskit.IsWhitespace(character) || character == '/' || character == '>' {
			break
		}
		index += width
	}
	for index < len(text) {
		switch text[index] {
		case '>':
			return false
		case '{':
			index = expressionEnd(text, index)
		case '=':
			index = attributeEnd(text, index+1)
		default:
			start := index
			for index < len(text) {
				character, width := utf8.DecodeRuneInString(text[index:])
				if jskit.IsWhitespace(character) || strings.ContainsRune("=/>\"'{", character) {
					break
				}
				index += width
			}
			name := text[start:index]
			if stateDirective.MatchString(name) || (component && strings.HasPrefix(name, "bind:") && name != "bind:this") {
				return true
			}
			if index == start {
				_, width := utf8.DecodeRuneInString(text[index:])
				index += width
			}
		}
		if index < 0 {
			return false
		}
	}
	return false
}

// SvelteEachFindings reports unkeyed or index-keyed rows containing state.
func SvelteEachFindings(document *template.MarkupDocument, tags []template.SvelteTag) []*rule.Finding {
	findings := []*rule.Finding{}
	text := document.Text
	blocks := eachBlocks(tags, len(text))
	if len(blocks) == 0 {
		return findings
	}
	starts := template.LineStartOffsets(text)
	var stateful []int
	// Continue from the previous element of the same line: a minified file has all of them on one.
	line, column, offset := 0, 0, 0
	for _, element := range template.WalkElements(document.Roots) {
		if element.Line != line || element.Column < column {
			line, column, offset = element.Line, 1, starts[element.Line-1]
		}
		offset += tsx.ByteOffset(text[offset:], element.Column-column)
		column = element.Column
		if holdsRowState(element.TagName, text, offset) {
			stateful = append(stateful, offset)
		}
	}
	slices.Sort(stateful)
	// Blocks also arrive in source order. Convert each UTF-8 prefix only once.
	lineIndex, blockOffset, blockColumn := 0, 0, 1
	for _, block := range blocks {
		// Opening order lets us discard earlier controls even for nested loops.
		for len(stateful) > 0 && stateful[0] < block.bodyStart {
			stateful = stateful[1:]
		}
		if len(stateful) == 0 || stateful[0] >= block.bodyEnd {
			continue
		}
		for lineIndex+1 < len(starts) && starts[lineIndex+1] <= block.start {
			lineIndex++
			blockOffset, blockColumn = starts[lineIndex], 1
		}
		blockColumn += tsx.UTF16Len(text[blockOffset:block.start])
		blockOffset = block.start
		if finding := eachFinding(block.content, document.File, lineIndex+1, blockColumn); finding != nil {
			findings = append(findings, finding)
		}
	}
	return findings
}
