// Port of lib/accessibility/jinja-template.ts.
package template

import (
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// JinjaHtmlFile is jinjaHtmlFile.
var JinjaHtmlFile = jsre.MustCompile(`\.html?\.(?:jinja|jinja2|j2)$`, "i")

var blockStarts = jskit.NewSet("if", "for", "block", "macro", "call", "filter", "with", "autoescape", "trans")
var simpleTags = jskit.NewSet("include", "import", "from", "do", "break", "continue", "extends")
var rawTextTagPattern = jsre.MustCompile(`<(\/?)(script|style|textarea|title)(?=[\s/>])`, "gi")
var rawBlockEnd = jsre.MustCompile(`\{%[+-]?\s*endraw\s*[+-]?%\}`, "g")
var directiveName = jsre.MustCompile(`^[a-z][a-z0-9_]*`, "")
var setAssignment = jsre.MustCompile(`^set[^|]*=`, "")

func hasUnbalancedRawTextTag(slice string) bool {
	depth := jskit.NewMap[string, int]()
	for _, match := range rawTextTagPattern.All(slice) {
		slash, _ := match.Group(1)
		isClose := slash == "/"
		tagName, _ := match.Group(2)
		name := jskit.ToLowerCase(tagName)
		current, _ := depth.Get(name)
		next := current + 1
		if isClose {
			next = current - 1
		}
		if next < 0 {
			return true
		}
		depth.Set(name, next)
	}
	for _, count := range depth.Values() {
		if count != 0 {
			return true
		}
	}
	return false
}

func isNameCharacter(character byte) bool {
	return isWordCharacter(character) || character == ':' || character == '-'
}

func insideTagName(text string, start int) bool {
	index := start
	for index > 0 && isNameCharacter(text[index-1]) {
		index--
	}
	return index > 0 && (text[index-1] == '<' || (index > 1 && text[index-2] == '<' && text[index-1] == '/'))
}

func tagEnd(text string, start int, closer string) int {
	var quote byte
	braces := 0
	for index := start; index < len(text); index++ {
		character := text[index]
		if quote != 0 {
			if character == '\\' {
				index++
			} else if character == quote {
				quote = 0
			}
		} else if braces == 0 && strings.HasPrefix(text[index:], closer) {
			return index + len(closer)
		} else if character == '"' || character == '\'' {
			quote = character
		} else if character == '{' {
			braces++
		} else if character == '}' && braces > 0 {
			braces--
		}
	}
	return -1
}

type maskState struct {
	text   string
	pieces []string
	blocks []string
	cursor int
	// blockStart is where the outermost open block starts.
	blockStart int
	// extendsStart is where the first `{% extends %}` starts, -1 when there is none.
	extendsStart int
	// input is text prepared for the raw blocks, which would each decode it again otherwise.
	input *jsre.Input
}

// maskNonLineBreaks is `text.replaceAll(/[^\r\n]/g, ' ')`: one space for every UTF-16 unit that is not a line break, so
// the columns of the masked text stay those of the original.
func maskNonLineBreaks(text string) string {
	var masked strings.Builder
	for _, character := range text {
		if character == '\r' || character == '\n' {
			masked.WriteRune(character)
			continue
		}
		masked.WriteString(" ")
		if utf8.RuneLen(character) == 4 {
			masked.WriteString(" ")
		}
	}
	return masked.String()
}

func appendMasked(state *maskState, start int, end int, opening string, closing string) {
	state.pieces = append(state.pieces,
		sliceText(state.text, state.cursor, start),
		opening,
		maskNonLineBreaks(sliceText(state.text, start+2, end-2)),
		closing,
	)
	state.cursor = end
}

// handleJinjaStatement returns the offset to go on from, or ok false where the TS returns undefined.
func handleJinjaStatement(state *maskState, start int, end int) (int, bool) {
	directive := sliceText(state.text, start+2, end-2)
	if strings.HasPrefix(directive, "+") || strings.HasPrefix(directive, "-") {
		directive = directive[1:]
	}
	directive = jskit.TrimStart(directive)
	name := ""
	if match := directiveName.Exec(directive); match != nil {
		name = match.Groups[0]
	}
	if name == "raw" {
		if state.input == nil {
			state.input = jsre.NewInput(state.text)
		}
		rawEnd := rawBlockEnd.ExecInput(state.input, end)
		if rawEnd == nil {
			return 0, false
		}
		rawEndIndex := rawEnd.End()
		if len(state.blocks) == 0 {
			if hasUnbalancedRawTextTag(sliceText(state.text, start, rawEndIndex)) {
				return 0, false
			}
			appendMasked(state, start, rawEndIndex, "{%", "%}")
		}
		return rawEndIndex, true
	}
	// A block capture may pass keyword arguments to a filter after the pipe.
	if name != "" && (blockStarts.Has(name) || (name == "set" && !setAssignment.Test(directive))) {
		if len(state.blocks) == 0 {
			state.blockStart = start
		}
		state.blocks = append(state.blocks, name)
		return end, true
	}
	if strings.HasPrefix(name, "end") {
		if len(state.blocks) == 0 {
			return 0, false
		}
		popped := state.blocks[len(state.blocks)-1]
		state.blocks = state.blocks[:len(state.blocks)-1]
		if popped != name[3:] {
			return 0, false
		}
		if len(state.blocks) == 0 {
			if hasUnbalancedRawTextTag(sliceText(state.text, state.blockStart, end)) {
				return 0, false
			}
			appendMasked(state, state.blockStart, end, "{%", "%}")
		}
		return end, true
	}
	if name != "" && (simpleTags.Has(name) || name == "set") {
		return handleSimpleTag(state, name, start, end), true
	}
	if continuesOpenBlock(name, state.blocks) {
		return end, true
	}
	return 0, false
}

func handleSimpleTag(state *maskState, name string, start int, end int) int {
	if name == "extends" && state.extendsStart == -1 {
		state.extendsStart = start
	}
	if len(state.blocks) == 0 {
		appendMasked(state, start, end, "{%", "%}")
	}
	return end
}

// continuesOpenBlock: `else`/`elif` inside any open block, `pluralize` inside `trans`.
func continuesOpenBlock(name string, blocks []string) bool {
	if name == "pluralize" {
		return len(blocks) > 0 && blocks[len(blocks)-1] == "trans"
	}
	return (name == "else" || name == "elif") && len(blocks) > 0
}

// nextJinjaTag is `/\{([{%#])/g` at or after `from`: the offset of the match, or -1.
func nextJinjaTag(text string, from int) int {
	for index := from; index+1 < len(text); index++ {
		if text[index] == '{' && (text[index+1] == '{' || text[index+1] == '%' || text[index+1] == '#') {
			return index
		}
	}
	return -1
}

// MaskJinja preserves UTF-16 columns and line breaks while removing template-only text from the HTML tokenizer's input.
// The second result is false where the TS returns undefined. Masked text becomes one space per UTF-16 unit, so its byte
// offsets differ from the original ones where the masked text was not ASCII.
func MaskJinja(text string) (string, bool) {
	state := &maskState{text: text, extendsStart: -1}
	lastIndex := 0
	for {
		start := nextJinjaTag(text, lastIndex)
		if start == -1 {
			break
		}
		kind := text[start+1]
		matched := text[start : start+2]
		afterTag := start + 2
		closing := "}}"
		if kind != '{' {
			closing = string(kind) + "}"
		}
		var end int
		if kind == '#' {
			index := -1
			if found := strings.Index(text[afterTag:], closing); found != -1 {
				index = afterTag + found
			}
			if index < 0 {
				end = -1
			} else {
				end = index + len(closing)
			}
		} else {
			end = tagEnd(text, afterTag, closing)
		}
		if end < 0 {
			return "", false
		}
		if kind != '%' {
			if kind == '#' && insideTagName(text, start) {
				return "", false
			}
			if len(state.blocks) == 0 {
				appendMasked(state, start, end, matched, closing)
			}
			lastIndex = end
			continue
		}
		next, ok := handleJinjaStatement(state, start, end)
		if !ok {
			return "", false
		}
		lastIndex = next
	}
	if len(state.blocks) > 0 {
		return "", false
	}
	masked := strings.Join(state.pieces, "") + sliceText(text, state.cursor, len(text))
	// A child template renders its parent with the child's blocks filled in; its own markup after `{% extends %}` is
	// not output outside those blocks, which stay masked like any other block.
	if state.extendsStart == -1 {
		return masked, true
	}
	maskedExtendsStart := tsx.ByteOffset(masked, tsx.UTF16Offset(text, state.extendsStart))
	return masked[:maskedExtendsStart] + maskNonLineBreaks(masked[maskedExtendsStart:]), true
}
