package filesci

import (
	"math"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A minimal HCL reader for the Terraform checks: blocks with labels, attributes, quoted strings,
// heredocs and comments. Every character is read once. Expressions it does not model, such as
// references, function calls and interpolated strings, become an opaque value the checks skip.

// HclValueKind is the `kind` of an HclValue.
type HclValueKind string

const (
	HclString HclValueKind = "string"
	HclBool   HclValueKind = "bool"
	HclNumber HclValueKind = "number"
	HclList   HclValueKind = "list"
	HclOther  HclValueKind = "other"
)

// HclValue is the HclValue union: Kind says which of the other fields is set (String: Value and Literal; Bool: Bool;
// Number: Number; List: Items).
type HclValue struct {
	Kind    HclValueKind
	Value   string
	Literal bool
	Bool    bool
	Number  float64
	Items   []HclValue
}

// HclAttribute is the HclAttribute interface.
type HclAttribute struct {
	Name   string
	Line   int
	Column int
	Value  HclValue
}

// HclBlock is the HclBlock interface.
type HclBlock struct {
	Type       string
	Labels     []string
	Line       int
	Column     int
	Attributes *jskit.Map[string, HclAttribute]
	Blocks     []*HclBlock
}

type hclTokenKind int

const (
	tokenIdent hclTokenKind = iota
	tokenString
	tokenNumber
	tokenPunct
	tokenNewline
)

type hclToken struct {
	kind    hclTokenKind
	text    string
	literal bool
	line    int
	column  int
}

// Deeper nesting is valid HCL but never needed by the checks; it is skipped instead of recursed into.
const maxNesting = 32

var templateMarker = jsre.MustCompile(`(?:^|[^$%])[$%]\{`, "")

var opaque = HclValue{Kind: HclOther}

// isNumberCharacter is `[\d.eE]`.
func isNumberCharacter(character byte) bool {
	return character >= '0' && character <= '9' || character == '.' || character == 'e' || character == 'E'
}

func isIdentifierStart(character byte) bool {
	return character >= 'A' && character <= 'Z' || character >= 'a' && character <= 'z' || character == '_'
}

// isIdentifierPart is `[\w-]`.
func isIdentifierPart(character byte) bool {
	return isIdentifierStart(character) || character >= '0' && character <= '9' || character == '-'
}

func isHclLineTerminator(text string, index int) bool {
	if index >= len(text) {
		return false
	}
	switch text[index] {
	case '\n', '\r':
		return true
	}
	character, _ := utf8.DecodeRuneInString(text[index:])
	return character == '\u2028' || character == '\u2029'
}

// heredocMarker is `heredocStart` (/<<-?([A-Za-z_][\w-]*)[ \t]*\r?$/my) matched at `start`: the marker name, and false
// when the text there does not open a heredoc. The `$` of the multiline pattern holds at the end of the text and before
// any line terminator, which also covers the optional carriage return.
func heredocMarker(text string, start int) (string, bool) {
	if !strings.HasPrefix(text[start:], "<<") {
		return "", false
	}
	position := start + 2
	if position < len(text) && text[position] == '-' {
		position++
	}
	if position >= len(text) || !isIdentifierStart(text[position]) {
		return "", false
	}
	markerStart := position
	for position < len(text) && isIdentifierPart(text[position]) {
		position++
	}
	markerEnd := position
	for position < len(text) && (text[position] == ' ' || text[position] == '\t') {
		position++
	}
	if position < len(text) && !isHclLineTerminator(text, position) {
		return "", false
	}
	return text[markerStart:markerEnd], true
}

type quotedString struct {
	end     int
	value   string
	literal bool
}

// Reads a quoted template from its opening quote. A quoted string cannot span lines, so an
// unterminated one ends at the line break.
func readQuoted(text string, start int, nesting int) quotedString {
	var value strings.Builder
	literal := true
	index := start + 1
	for index < len(text) {
		character := text[index]
		if character == '"' {
			return quotedString{end: index + 1, value: value.String(), literal: literal}
		}
		if character == '\n' {
			break
		}
		if character == '\\' {
			if index+1 < len(text) {
				escaped, size := utf8.DecodeRuneInString(text[index+1:])
				switch escaped {
				case 'n':
					value.WriteByte('\n')
				case 'r':
					value.WriteByte('\r')
				case 't':
					value.WriteByte('\t')
				default:
					value.WriteString(text[index+1 : index+1+size])
				}
				index += 1 + size
			} else {
				index += 2
			}
			continue
		}
		if (character == '$' || character == '%') && index+2 < len(text) && text[index+1] == character && text[index+2] == '{' {
			value.WriteByte(character)
			value.WriteByte('{')
			index += 3
			continue
		}
		if (character == '$' || character == '%') && index+1 < len(text) && text[index+1] == '{' {
			literal = false
			index = skipTemplateExpression(text, index+2, nesting)
			continue
		}
		_, size := utf8.DecodeRuneInString(text[index:])
		value.WriteString(text[index : index+size])
		index += size
	}
	return quotedString{end: index, value: value.String(), literal: false}
}

// Skips a `${ ... }` sequence, including nested quoted strings, and returns the index after its brace.
func skipTemplateExpression(text string, start int, nesting int) int {
	braces := 1
	index := start
	for index < len(text) {
		character := text[index]
		if character == '\n' {
			return index
		}
		if character == '"' && nesting < maxNesting {
			index = readQuoted(text, index, nesting+1).end
			continue
		}
		if character == '{' {
			braces++
		} else if character == '}' {
			braces--
			if braces == 0 {
				return index + 1
			}
		}
		index++
	}
	return index
}

func tokenize(text string) []hclToken {
	tokens := []hclToken{}
	index := 0
	line := 1
	lineStart := 0
	// Columns count UTF-16 units from the start of the line; the last answer is kept so a long line is read once.
	columnLineStart, columnByte, columnUnits := 0, 0, 0
	columnAt := func(start int) int {
		if columnLineStart != lineStart || start < columnByte {
			columnLineStart, columnByte, columnUnits = lineStart, lineStart, 0
		}
		columnUnits += tsx.UTF16Len(text[columnByte:start])
		columnByte = start
		return columnUnits + 1
	}
	push := func(kind hclTokenKind, start int, tokenText string, literal bool) {
		tokens = append(tokens, hclToken{kind: kind, text: tokenText, literal: literal, line: line, column: columnAt(start)})
	}
	// Reads only up to `to`: searching for the next line break would read past a comment on a long
	// line, and a line of many comments would be read once per comment.
	skipLines := func(from int, to int) {
		for position := from; position < to; position++ {
			if text[position] != '\n' {
				continue
			}
			line++
			lineStart = position + 1
		}
	}
	for index < len(text) {
		character := text[index]
		var next byte
		if index+1 < len(text) {
			next = text[index+1]
		}
		if character == '\n' {
			push(tokenNewline, index, "\n", true)
			index++
			line++
			lineStart = index
		} else if character == ' ' || character == '\t' || character == '\r' {
			index++
		} else if character == '#' || (character == '/' && next == '/') {
			end := strings.IndexByte(text[index:], '\n')
			if end == -1 {
				index = len(text)
			} else {
				index += end
			}
		} else if character == '/' && next == '*' {
			close := strings.Index(text[index+2:], "*/")
			end := len(text)
			if close != -1 {
				end = index + 2 + close + 2
			}
			skipLines(index, end)
			index = end
		} else if character == '"' {
			quoted := readQuoted(text, index, 0)
			push(tokenString, index, quoted.value, quoted.literal)
			index = quoted.end
		} else if _, isHeredoc := heredocMarker(text, index); character == '<' && next == '<' && isHeredoc {
			heredoc := readHeredoc(text, index)
			push(tokenString, index, heredoc.value, heredoc.literal)
			skipLines(index, heredoc.end)
			index = heredoc.end
		} else if isIdentifierStart(character) {
			start := index
			for index < len(text) && isIdentifierPart(text[index]) {
				index++
			}
			push(tokenIdent, start, text[start:index], true)
		} else if character >= '0' && character <= '9' {
			start := index
			for index < len(text) && isNumberCharacter(text[index]) {
				index++
			}
			push(tokenNumber, start, text[start:index], true)
		} else {
			_, size := utf8.DecodeRuneInString(text[index:])
			push(tokenPunct, index, text[index:index+size], true)
			index += size
		}
	}
	return tokens
}

// Reads a heredoc from `<<` to its closing marker line; end is the index of that line's break.
func readHeredoc(text string, start int) quotedString {
	marker, _ := heredocMarker(text, start)
	body := []string{}
	lineEnd := indexByteFrom(text, '\n', start)
	for lineEnd != -1 {
		contentStart := lineEnd + 1
		lineEnd = indexByteFrom(text, '\n', contentStart)
		contentEnd := len(text)
		if lineEnd != -1 {
			contentEnd = lineEnd
		}
		content := text[contentStart:contentEnd]
		if jskit.Trim(content) == marker {
			break
		}
		body = append(body, content)
	}
	value := strings.Join(body, "\n")
	end := len(text)
	if lineEnd != -1 {
		end = lineEnd
	}
	return quotedString{end: end, value: value, literal: !templateMarker.Test(value)}
}

// indexByteFrom is text.indexOf(character, from).
func indexByteFrom(text string, character byte, from int) int {
	if from > len(text) {
		return -1
	}
	found := strings.IndexByte(text[from:], character)
	if found == -1 {
		return -1
	}
	return from + found
}

func isClosingBracket(text string) bool {
	return text == ")" || text == "]" || text == "}"
}

func isOpeningBracket(text string) bool {
	return text == "(" || text == "[" || text == "{"
}

func isPunct(tokens []hclToken, index int, text string) bool {
	return index >= 0 && index < len(tokens) && tokens[index].kind == tokenPunct && tokens[index].text == text
}

// Index after an attribute expression: the line break or closing bracket at bracket depth zero.
func expressionEnd(tokens []hclToken, start int, listItem bool) int {
	depth := 0
	for index := start; index < len(tokens); index++ {
		token := tokens[index]
		if token.kind == tokenNewline && depth == 0 {
			return index
		}
		if token.kind != tokenPunct {
			continue
		}
		if listItem && token.text == "," && depth == 0 {
			return index
		}
		if isOpeningBracket(token.text) {
			depth++
		} else if isClosingBracket(token.text) {
			if depth == 0 {
				return index
			}
			depth--
		}
	}
	return len(tokens)
}

// Index after the brace that closes the block opened at start.
func skipBalanced(tokens []hclToken, start int) int {
	depth := 0
	for index := start; index < len(tokens); index++ {
		if isPunct(tokens, index, "{") {
			depth++
		} else if isPunct(tokens, index, "}") {
			depth--
			if depth == 0 {
				return index + 1
			}
		}
	}
	return len(tokens)
}

type parsedValue struct {
	value HclValue
	end   int
}

func parseValue(tokens []hclToken, start int, nesting int) *parsedValue {
	if start >= len(tokens) {
		return nil
	}
	token := tokens[start]
	if token.kind == tokenString {
		return &parsedValue{value: HclValue{Kind: HclString, Value: token.text, Literal: token.literal}, end: start + 1}
	}
	if token.kind == tokenNumber {
		return &parsedValue{value: HclValue{Kind: HclNumber, Number: hclNumber(token.text)}, end: start + 1}
	}
	if isPunct(tokens, start, "-") && start+1 < len(tokens) && tokens[start+1].kind == tokenNumber {
		return &parsedValue{value: HclValue{Kind: HclNumber, Number: -hclNumber(tokens[start+1].text)}, end: start + 2}
	}
	if token.kind == tokenIdent && (token.text == "true" || token.text == "false") {
		return &parsedValue{value: HclValue{Kind: HclBool, Bool: token.text == "true"}, end: start + 1}
	}
	if !isPunct(tokens, start, "[") {
		return nil
	}
	items := []HclValue{}
	index := start + 1
	for index < len(tokens) {
		if isPunct(tokens, index, "]") {
			return &parsedValue{value: HclValue{Kind: HclList, Items: items}, end: index + 1}
		}
		var item *parsedValue
		if nesting < maxNesting {
			item = parseValue(tokens, index, nesting+1)
		}
		if item != nil && (isPunct(tokens, item.end, ",") || isPunct(tokens, item.end, "]")) {
			items = append(items, item.value)
			index = item.end
		} else {
			// A reference, function call or conditional is opaque only up to the next top-level comma.
			end := expressionEnd(tokens, index, true)
			if end == index || end == len(tokens) {
				return nil
			}
			items = append(items, opaque)
			index = end
		}
		if isPunct(tokens, index, ",") {
			index++
		} else if !isPunct(tokens, index, "]") {
			return nil
		}
	}
	return nil
}

// hclNumber is Number(text) of a number token; NaN where JavaScript gives NaN.
func hclNumber(text string) float64 {
	number, valid := jskit.ToNumber(text)
	if !valid {
		return math.NaN()
	}
	return number
}

func valueOf(tokens []hclToken) HclValue {
	parsed := parseValue(tokens, 0, 0)
	if parsed != nil && parsed.end == len(tokens) {
		return parsed.value
	}
	return opaque
}

type parsedBody struct {
	attributes *jskit.Map[string, HclAttribute]
	blocks     []*HclBlock
	end        int
}

func parseBody(tokens []hclToken, start int, nesting int) parsedBody {
	attributes := jskit.NewMap[string, HclAttribute]()
	blocks := []*HclBlock{}
	index := start
	for index < len(tokens) {
		token := tokens[index]
		if token.kind == tokenNewline {
			index++
			continue
		}
		if isPunct(tokens, index, "}") {
			if nesting > 0 {
				return parsedBody{attributes: attributes, blocks: blocks, end: index + 1}
			}
			index++
			continue
		}
		if token.kind == tokenIdent && isPunct(tokens, index+1, "=") && !isPunct(tokens, index+2, "=") {
			end := expressionEnd(tokens, index+2, false)
			expression := tokensWithoutNewlines(tokens, index+2, end)
			attributes.Set(token.text, HclAttribute{Name: token.text, Line: token.line, Column: token.column, Value: valueOf(expression)})
			index = end
			continue
		}
		labelEnd := index + 1
		for labelEnd < len(tokens) && (tokens[labelEnd].kind == tokenString || tokens[labelEnd].kind == tokenIdent) {
			labelEnd++
		}
		if token.kind == tokenIdent && isPunct(tokens, labelEnd, "{") {
			labels := []string{}
			for _, label := range tokens[index+1 : labelEnd] {
				labels = append(labels, label.text)
			}
			if nesting >= maxNesting {
				index = skipBalanced(tokens, labelEnd)
				continue
			}
			body := parseBody(tokens, labelEnd+1, nesting+1)
			blocks = append(blocks, &HclBlock{
				Type: token.text, Labels: labels, Line: token.line, Column: token.column,
				Attributes: body.attributes, Blocks: body.blocks,
			})
			index = body.end
			continue
		}
		// Not an attribute or a block: skip the rest of the line.
		index = max(expressionEnd(tokens, index+1, false), index+1)
	}
	return parsedBody{attributes: attributes, blocks: blocks, end: len(tokens)}
}

// tokensWithoutNewlines copies tokens[start:end] without the line breaks; it is empty when start is not before end.
func tokensWithoutNewlines(tokens []hclToken, start int, end int) []hclToken {
	kept := []hclToken{}
	if start >= end {
		return kept
	}
	for _, candidate := range tokens[start:end] {
		if candidate.kind != tokenNewline {
			kept = append(kept, candidate)
		}
	}
	return kept
}

// ParseHcl is parseHcl.
func ParseHcl(text string) []*HclBlock {
	return parseBody(tokenize(text), 0, 0).blocks
}
