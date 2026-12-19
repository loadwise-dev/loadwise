package analysismodule

import (
	"math"
	"strconv"
	"strings"

	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
)

// A reader for the YAML subset an exercise manifest (`*.info.yml`) is written in, standing in for the `yaml` package's
// `parse(text, { maxAliasCount: 0 })`. It reads block mappings and sequences, plain, quoted and block scalars and
// single-line flow collections with the YAML 1.2 core schema. Anything outside that subset (anchors, aliases, tags,
// directives, explicit keys, more than one document, an indentation indicator) is reported as a parse failure, which
// the caller treats as "no evidence", the same way it treats a parser error: a manifest this reader cannot follow never
// lists an identifier.

type yamlKind int

const (
	yamlNull yamlKind = iota
	yamlBoolean
	yamlNumber
	yamlString
	yamlMapping
	yamlSequence
)

type yamlEntry struct {
	key   string
	value *yamlValue
}

type yamlValue struct {
	kind yamlKind
	// number is the value of a yamlNumber.
	number  float64
	entries []yamlEntry
	items   []*yamlValue
}

// get is `mapping[key]`; nil when the key is absent.
func (value *yamlValue) get(key string) *yamlValue {
	for _, entry := range value.entries {
		if entry.key == key {
			return entry.value
		}
	}
	return nil
}

var (
	yamlLineBreak   = jsre.MustCompile(`\r\n|\r|\n`, "")
	yamlIntegerText = jsre.MustCompile(`^[-+]?[0-9]+$`, "")
	yamlOctalText   = jsre.MustCompile(`^0o[0-7]+$`, "")
	yamlHexText     = jsre.MustCompile(`^0x[0-9a-fA-F]+$`, "")
	yamlFloatText   = jsre.MustCompile(`^[-+]?(?:\.[0-9]+|[0-9]+(?:\.[0-9]*)?)(?:[eE][-+]?[0-9]+)?$`, "")
)

type yamlReader struct {
	lines    []string
	position int
	failed   bool
}

// parseYamlDocument returns ok=false when the text is not valid, or not inside the subset.
func parseYamlDocument(text string) (*yamlValue, bool) {
	reader := &yamlReader{lines: yamlLineBreak.Split(strings.TrimPrefix(text, "\uFEFF"))}
	reader.skipBlank()
	if reader.failed {
		return nil, false
	}
	if reader.position < len(reader.lines) && strings.HasPrefix(reader.lines[reader.position], "%") {
		return nil, false
	}
	if reader.position < len(reader.lines) && reader.lines[reader.position] == "---" {
		reader.position++
		reader.skipBlank()
	}
	if reader.failed {
		return nil, false
	}
	if reader.position >= len(reader.lines) {
		return &yamlValue{kind: yamlNull}, true
	}
	value := reader.parseNode(-1)
	reader.skipBlank()
	if reader.failed || reader.position < len(reader.lines) {
		return nil, false
	}
	return value, true
}

func (reader *yamlReader) fail() *yamlValue {
	reader.failed = true
	return &yamlValue{kind: yamlNull}
}

// indentOf is the number of leading spaces of a line; ok is false when the line is indented with a tab.
func indentOf(line string) (int, bool) {
	indent := 0
	for indent < len(line) && line[indent] == ' ' {
		indent++
	}
	return indent, !(indent < len(line) && line[indent] == '\t')
}

func isBlankLine(line string) bool {
	return strings.TrimLeft(line, " \t") == ""
}

func isCommentLine(line string) bool {
	return strings.HasPrefix(strings.TrimLeft(line, " \t"), "#")
}

// skipBlank moves past blank and comment-only lines.
func (reader *yamlReader) skipBlank() {
	for reader.position < len(reader.lines) {
		line := reader.lines[reader.position]
		if !isBlankLine(line) && !isCommentLine(line) {
			return
		}
		reader.position++
	}
}

// peek returns the next content line, its indentation and its text after the indentation. ok is false at the end
// of the text or on a failure.
func (reader *yamlReader) peek() (indent int, content string, ok bool) {
	reader.skipBlank()
	if reader.failed || reader.position >= len(reader.lines) {
		return 0, "", false
	}
	line := reader.lines[reader.position]
	indent, spaced := indentOf(line)
	if !spaced {
		reader.failed = true
		return 0, "", false
	}
	return indent, line[indent:], true
}

func isSequenceEntry(content string) bool {
	return content == "-" || strings.HasPrefix(content, "- ")
}

// parseNode reads the block node that starts at the next content line, which must be indented deeper than parentIndent.
func (reader *yamlReader) parseNode(parentIndent int) *yamlValue {
	indent, content, ok := reader.peek()
	if !ok || indent <= parentIndent {
		return reader.fail()
	}
	if isSequenceEntry(content) {
		return reader.parseSequence(indent)
	}
	if _, _, isEntry := splitMappingKey(content); isEntry {
		return reader.parseMapping(indent)
	}
	reader.position++
	return reader.parseValue(content, parentIndent, false)
}

// splitMappingKey separates `key: rest`; ok is false when the text is not a mapping entry.
func splitMappingKey(content string) (key string, rest string, ok bool) {
	if content == "" {
		return "", "", false
	}
	switch content[0] {
	case '"', '\'':
		end, closed := closingQuote(content, 0)
		if !closed {
			return "", "", false
		}
		after := strings.TrimLeft(content[end+1:], " ")
		if after == ":" || strings.HasPrefix(after, ": ") {
			return content[1:end], strings.TrimPrefix(after, ":"), true
		}
		return "", "", false
	case '[', '{', '&', '*', '!', '|', '>', '%', '@', '`', '?', '#':
		return "", "", false
	}
	for index := 0; index < len(content); index++ {
		if content[index] != ':' {
			continue
		}
		if index+1 == len(content) || content[index+1] == ' ' || content[index+1] == '\t' {
			return strings.TrimRight(content[:index], " \t"), content[index+1:], true
		}
	}
	return "", "", false
}

// closingQuote finds the quote that closes the one at start on the same line.
func closingQuote(text string, start int) (int, bool) {
	quote := text[start]
	for index := start + 1; index < len(text); index++ {
		switch {
		case quote == '"' && text[index] == '\\':
			index++
		case quote == '\'' && text[index] == '\'' && index+1 < len(text) && text[index+1] == '\'':
			index++
		case text[index] == quote:
			return index, true
		}
	}
	return 0, false
}

func (reader *yamlReader) parseMapping(indent int) *yamlValue {
	mapping := &yamlValue{kind: yamlMapping}
	for {
		lineIndent, content, ok := reader.peek()
		if !ok || lineIndent < indent {
			return mapping
		}
		if lineIndent > indent || isSequenceEntry(content) {
			return reader.fail()
		}
		key, rest, isEntry := splitMappingKey(content)
		if !isEntry || mapping.get(key) != nil {
			return reader.fail()
		}
		reader.position++
		value := reader.parseValue(rest, indent, true)
		if reader.failed {
			return mapping
		}
		mapping.entries = append(mapping.entries, yamlEntry{key: key, value: value})
	}
}

func (reader *yamlReader) parseSequence(indent int) *yamlValue {
	sequence := &yamlValue{kind: yamlSequence}
	for {
		lineIndent, content, ok := reader.peek()
		if !ok || lineIndent < indent {
			return sequence
		}
		if lineIndent > indent || !isSequenceEntry(content) {
			return reader.fail()
		}
		after := content[1:]
		rest := strings.TrimLeft(after, " ")
		column := indent + 1 + (len(after) - len(rest))
		var item *yamlValue
		switch {
		case rest == "" || strings.HasPrefix(rest, "#"):
			reader.position++
			item = reader.parseValue("", indent, false)
		case isSequenceEntry(rest):
			reader.lines[reader.position] = strings.Repeat(" ", column) + rest
			item = reader.parseSequence(column)
		default:
			if _, _, isEntry := splitMappingKey(rest); isEntry {
				reader.lines[reader.position] = strings.Repeat(" ", column) + rest
				item = reader.parseMapping(column)
			} else {
				reader.position++
				item = reader.parseValue(rest, indent, false)
			}
		}
		if reader.failed {
			return sequence
		}
		sequence.items = append(sequence.items, item)
	}
}

// parseValue reads what follows a `key:` or a `-`: rest is the text on that line, parentIndent the indentation of the
// entry. The line of rest has already been consumed.
func (reader *yamlReader) parseValue(rest string, parentIndent int, allowSameIndentSequence bool) *yamlValue {
	rest = strings.TrimLeft(rest, " \t")
	if rest == "" || strings.HasPrefix(rest, "#") {
		indent, content, ok := reader.peek()
		if reader.failed {
			return reader.fail()
		}
		if ok && indent > parentIndent {
			return reader.parseNode(parentIndent)
		}
		if ok && allowSameIndentSequence && indent == parentIndent && isSequenceEntry(content) {
			return reader.parseSequence(parentIndent)
		}
		return &yamlValue{kind: yamlNull}
	}
	switch rest[0] {
	case '&', '*', '!', '%', '@', '`':
		return reader.fail()
	case '|', '>':
		return reader.parseBlockScalar(rest, parentIndent)
	case '"', '\'':
		return reader.parseQuoted(rest, parentIndent)
	case '[', '{':
		return reader.parseFlowLine(rest)
	}
	return reader.parsePlain(rest, parentIndent)
}

// withoutComment drops a ` #` comment from the end of a plain scalar line.
func withoutComment(text string) string {
	for index := 1; index < len(text); index++ {
		if text[index] == '#' && (text[index-1] == ' ' || text[index-1] == '\t') {
			return strings.TrimRight(text[:index], " \t")
		}
	}
	return strings.TrimRight(text, " \t")
}

func (reader *yamlReader) parsePlain(first string, parentIndent int) *yamlValue {
	text := withoutComment(first)
	if strings.Contains(text, ": ") || strings.Contains(text, ":\t") || strings.HasSuffix(text, ":") {
		return reader.fail()
	}
	multiline := false
	for reader.position < len(reader.lines) {
		line := reader.lines[reader.position]
		if isBlankLine(line) {
			reader.position++
			continue
		}
		indent, spaced := indentOf(line)
		if !spaced || indent <= parentIndent || isCommentLine(line) {
			break
		}
		continuation := withoutComment(line[indent:])
		if strings.Contains(continuation, ": ") || strings.HasSuffix(continuation, ":") {
			return reader.fail()
		}
		multiline = true
		reader.position++
	}
	if multiline {
		return &yamlValue{kind: yamlString}
	}
	return resolvePlainScalar(text)
}

// resolvePlainScalar is the YAML 1.2 core schema's type of a plain scalar.
func resolvePlainScalar(text string) *yamlValue {
	switch text {
	case "", "~", "null", "Null", "NULL":
		return &yamlValue{kind: yamlNull}
	case "true", "True", "TRUE", "false", "False", "FALSE":
		return &yamlValue{kind: yamlBoolean}
	case ".inf", ".Inf", ".INF", "+.inf", "+.Inf", "+.INF", "-.inf", "-.Inf", "-.INF", ".nan", ".NaN", ".NAN":
		return &yamlValue{kind: yamlNumber, number: math.NaN()}
	}
	switch {
	case yamlIntegerText.Test(text) || yamlFloatText.Test(text):
		number, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return &yamlValue{kind: yamlString}
		}
		return &yamlValue{kind: yamlNumber, number: number}
	case yamlOctalText.Test(text):
		number, err := strconv.ParseInt(text[2:], 8, 64)
		if err != nil {
			return &yamlValue{kind: yamlString}
		}
		return &yamlValue{kind: yamlNumber, number: float64(number)}
	case yamlHexText.Test(text):
		number, err := strconv.ParseInt(text[2:], 16, 64)
		if err != nil {
			return &yamlValue{kind: yamlString}
		}
		return &yamlValue{kind: yamlNumber, number: float64(number)}
	}
	return &yamlValue{kind: yamlString}
}

// parseQuoted reads a quoted scalar that may continue on following lines, which must be indented deeper than the entry.
func (reader *yamlReader) parseQuoted(first string, parentIndent int) *yamlValue {
	quote := first[0]
	text := first
	start := 0
	for {
		end, closed := closingQuoteFrom(text, start, quote)
		if closed {
			after := strings.TrimLeft(text[end+1:], " \t")
			if after != "" && !strings.HasPrefix(after, "#") {
				return reader.fail()
			}
			if quote == '"' && !validDoubleQuotedEscapes(text[1:end]) {
				return reader.fail()
			}
			return &yamlValue{kind: yamlString}
		}
		if reader.position >= len(reader.lines) {
			return reader.fail()
		}
		line := reader.lines[reader.position]
		reader.position++
		if isBlankLine(line) {
			continue
		}
		indent, spaced := indentOf(line)
		if !spaced || indent <= parentIndent {
			return reader.fail()
		}
		start = len(text) + 1
		text += "\n" + line[indent:]
	}
}

// closingQuoteFrom finds the quote that closes the scalar opened at the start of text, searching from offset.
func closingQuoteFrom(text string, offset int, quote byte) (int, bool) {
	for index := max(offset, 1); index < len(text); index++ {
		switch {
		case quote == '"' && text[index] == '\\':
			index++
		case quote == '\'' && text[index] == '\'' && index+1 < len(text) && text[index+1] == '\'':
			index++
		case text[index] == quote:
			return index, true
		}
	}
	return 0, false
}

// validDoubleQuotedEscapes checks every backslash escape of a double-quoted scalar's body.
func validDoubleQuotedEscapes(body string) bool {
	for index := 0; index < len(body); index++ {
		if body[index] != '\\' {
			continue
		}
		index++
		if index >= len(body) {
			return false
		}
		switch body[index] {
		case '0', 'a', 'b', 't', '\t', 'n', 'v', 'f', 'r', 'e', ' ', '"', '/', '\\', 'N', '_', 'L', 'P', '\n':
		case 'x', 'u', 'U':
			digits := map[byte]int{'x': 2, 'u': 4, 'U': 8}[body[index]]
			if index+digits >= len(body) {
				return false
			}
			if _, err := strconv.ParseUint(body[index+1:index+1+digits], 16, 32); err != nil {
				return false
			}
			index += digits
		default:
			return false
		}
	}
	return true
}

// parseBlockScalar reads a `|` or `>` scalar. An indentation indicator is outside the subset.
func (reader *yamlReader) parseBlockScalar(header string, parentIndent int) *yamlValue {
	indicators := withoutComment(header)[1:]
	for _, indicator := range indicators {
		if indicator != '+' && indicator != '-' {
			return reader.fail()
		}
	}
	blockIndent := -1
	for reader.position < len(reader.lines) {
		line := reader.lines[reader.position]
		if isBlankLine(line) {
			reader.position++
			continue
		}
		indent, spaced := indentOf(line)
		if !spaced || indent <= parentIndent || (blockIndent >= 0 && indent < blockIndent) {
			break
		}
		if blockIndent < 0 {
			blockIndent = indent
		}
		reader.position++
	}
	return &yamlValue{kind: yamlString}
}

// parseFlowLine reads a flow collection that sits on one line.
func (reader *yamlReader) parseFlowLine(text string) *yamlValue {
	value, end, ok := parseFlowValue(text, 0)
	if !ok {
		return reader.fail()
	}
	after := strings.TrimLeft(text[end:], " \t")
	if after != "" && !strings.HasPrefix(after, "#") {
		return reader.fail()
	}
	return value
}

func skipSpaces(text string, index int) int {
	for index < len(text) && (text[index] == ' ' || text[index] == '\t') {
		index++
	}
	return index
}

// parseFlowValue reads one flow node starting at index and returns it with the offset after it.
func parseFlowValue(text string, index int) (*yamlValue, int, bool) {
	index = skipSpaces(text, index)
	if index >= len(text) {
		return nil, index, false
	}
	switch text[index] {
	case '[':
		sequence := &yamlValue{kind: yamlSequence}
		index = skipSpaces(text, index+1)
		for index < len(text) && text[index] != ']' {
			item, next, ok := parseFlowValue(text, index)
			if !ok {
				return nil, index, false
			}
			sequence.items = append(sequence.items, item)
			index = skipSpaces(text, next)
			if index < len(text) && text[index] == ',' {
				index = skipSpaces(text, index+1)
			} else if index >= len(text) || text[index] != ']' {
				return nil, index, false
			}
		}
		if index >= len(text) {
			return nil, index, false
		}
		return sequence, index + 1, true
	case '{':
		mapping := &yamlValue{kind: yamlMapping}
		index = skipSpaces(text, index+1)
		for index < len(text) && text[index] != '}' {
			key, next, ok := parseFlowScalar(text, index, true)
			if !ok {
				return nil, index, false
			}
			index = skipSpaces(text, next)
			if index >= len(text) || text[index] != ':' || mapping.get(key.text) != nil {
				return nil, index, false
			}
			value, afterValue, ok := parseFlowValue(text, index+1)
			if !ok {
				return nil, index, false
			}
			mapping.entries = append(mapping.entries, yamlEntry{key: key.text, value: value})
			index = skipSpaces(text, afterValue)
			if index < len(text) && text[index] == ',' {
				index = skipSpaces(text, index+1)
			} else if index >= len(text) || text[index] != '}' {
				return nil, index, false
			}
		}
		if index >= len(text) {
			return nil, index, false
		}
		return mapping, index + 1, true
	}
	scalar, next, ok := parseFlowScalar(text, index, false)
	if !ok {
		return nil, index, false
	}
	return scalar.value, next, true
}

type flowScalar struct {
	text  string
	value *yamlValue
}

// parseFlowScalar reads a quoted or plain scalar inside a flow collection.
func parseFlowScalar(text string, index int, isKey bool) (flowScalar, int, bool) {
	index = skipSpaces(text, index)
	if index >= len(text) {
		return flowScalar{}, index, false
	}
	if text[index] == '"' || text[index] == '\'' {
		end, closed := closingQuoteFrom(text[index:], 0, text[index])
		if !closed || (text[index] == '"' && !validDoubleQuotedEscapes(text[index+1:index+end])) {
			return flowScalar{}, index, false
		}
		return flowScalar{text: text[index+1 : index+end], value: &yamlValue{kind: yamlString}}, index + end + 1, true
	}
	switch text[index] {
	case '&', '*', '!', '|', '>', '%', '@', '`':
		return flowScalar{}, index, false
	}
	start := index
	for index < len(text) {
		character := text[index]
		if character == ',' || character == ']' || character == '}' || character == '[' || character == '{' {
			break
		}
		if character == ':' && (index+1 >= len(text) || text[index+1] == ' ' || text[index+1] == ',' || text[index+1] == '}') && isKey {
			break
		}
		if character == ':' && index+1 < len(text) && text[index+1] == ' ' {
			return flowScalar{}, index, false
		}
		index++
	}
	plain := strings.TrimRight(text[start:index], " \t")
	return flowScalar{text: plain, value: resolvePlainScalar(plain)}, index, true
}

// isSafeInteger is `Number.isSafeInteger(number)`.
func isSafeInteger(number float64) bool {
	return !math.IsNaN(number) && !math.IsInf(number, 0) && number == math.Trunc(number) && math.Abs(number) <= 9007199254740991
}
