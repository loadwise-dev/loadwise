// Port of node_modules/yaml/dist/parse/lexer.js (npm yaml 2.9.1).
package yamlkit

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// The lexer works on the UTF-8 bytes of the input. Every character the state machine compares is ASCII,
// so only the byte order mark and lookahead across a non-ASCII character need special handling.
// Parser converts lengths with UTF16Length. A negative character stands for the JS
// `undefined` past the end of the buffer.

const noChar = -1

type lexerState int

const (
	stateNone lexerState = iota
	stateStream
	stateLineStart
	stateBlockStart
	stateDoc
	stateFlow
	stateQuotedScalar
	stateBlockScalar
	statePlainScalar
)

func isEmpty(char int) bool {
	switch char {
	case noChar, ' ', '\n', '\r', '\t':
		return true
	}
	return false
}

func isHexDigit(char int) bool {
	return (char >= '0' && char <= '9') || (char >= 'A' && char <= 'F') || (char >= 'a' && char <= 'f')
}

const tagChars = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz-#;/?:@&=+$_.!~*'()"

func isTagChar(char int) bool {
	return char != noChar && strings.IndexByte(tagChars, byte(char)) >= 0
}

func isFlowIndicatorChar(char int) bool {
	return char == ',' || char == '[' || char == ']' || char == '{' || char == '}'
}

func isNotAnchorChar(char int) bool {
	if char == noChar {
		return true
	}
	return char == ' ' || char == ',' || char == '[' || char == ']' || char == '{' || char == '}' ||
		char == '\n' || char == '\r' || char == '\t'
}

// jsSlice is `string.slice(start, end)` for the indexes the lexer produces.
func jsSlice(text string, start int, end int) string {
	length := len(text)
	if start < 0 {
		start = max(length+start, 0)
	}
	if end < 0 {
		end = max(length+end, 0)
	}
	start = min(start, length)
	end = min(end, length)
	if start >= end {
		return ""
	}
	return text[start:end]
}

// jsSubstring is `string.substring(start, end)`: negative indexes become 0 and swapped bounds are ordered.
func jsSubstring(text string, start int, end int) string {
	length := len(text)
	start = min(max(start, 0), length)
	end = min(max(end, 0), length)
	if start > end {
		start, end = end, start
	}
	return text[start:end]
}

// Lexer splits an input string into lexical tokens, i.e. smaller strings that are easily identifiable by
// TokenTypeOf.
//
// Lexing starts always in a "stream" context. Incomplete input may be buffered until a complete token can
// be emitted. In addition to slices of the original input, the control strings DOCUMENT, FLOWEND, SCALAR
// and BOM may also be emitted.
type Lexer struct {
	// atEnd: whether the end of the current buffer marks the end of all input.
	atEnd bool
	// blockScalarIndent is the explicit indent set in a block scalar header, as an offset from the current
	// minimum indent, so e.g. 1 from a header `|2+`. -1 if not explicitly set.
	blockScalarIndent int
	// blockScalarKeep: block scalars that include a + (keep) chomping indicator in their header include
	// trailing empty lines, which are otherwise excluded from the scalar's contents.
	blockScalarKeep bool
	buffer          string
	// flowKey notes whether the map value indicator : can immediately follow this node within a flow context.
	flowKey bool
	// flowLevel is the count of surrounding flow collection levels.
	flowLevel int
	// indentNext is the minimum level of indentation required for next lines to be parsed as a part of the
	// current scalar value.
	indentNext int
	// indentValue is the indentation level of the current line.
	indentValue int
	// lineEndPos is the position of the next \n character; lineEndKnown is false for the JS `null`.
	lineEndPos   int
	lineEndKnown bool
	// next is the state of the lexer when it reached the end of incomplete input.
	next lexerState
	pos  int

	emit func(string)
}

// NewLexer returns a lexer in its initial state.
func NewLexer() *Lexer {
	return &Lexer{blockScalarIndent: -1}
}

// Lex generates YAML tokens from source and passes each to emit in order. If incomplete, a part of the
// last line may be left as a buffer for the next call.
func (lexer *Lexer) Lex(source string, incomplete bool, emit func(string)) {
	lexer.emit = emit
	if source != "" {
		if lexer.buffer != "" {
			lexer.buffer += source
		} else {
			lexer.buffer = source
		}
		lexer.lineEndKnown = false
	}
	lexer.atEnd = !incomplete
	next := lexer.next
	if next == stateNone {
		next = stateStream
	}
	for next != stateNone && (incomplete || lexer.hasChars(1)) {
		next = lexer.parseNext(next)
	}
}

func (lexer *Lexer) at(index int) int {
	if index < 0 || index >= len(lexer.buffer) {
		return noChar
	}
	return int(lexer.buffer[index])
}

func (lexer *Lexer) atLineEnd() bool {
	index := lexer.pos
	char := lexer.at(index)
	for char == ' ' || char == '\t' {
		index++
		char = lexer.at(index)
	}
	if char == noChar || char == '#' || char == '\n' {
		return true
	}
	if char == '\r' {
		return lexer.at(index+1) == '\n'
	}
	return false
}

func (lexer *Lexer) charAt(n int) int {
	return lexer.at(lexer.pos + n)
}

// The dedent check looks one JS code unit ahead even when the first character is not an ASCII indicator.
func (lexer *Lexer) secondUnitIsEmpty() bool {
	first, size := utf8.DecodeRuneInString(lexer.buffer[lexer.pos:])
	return utf16.RuneLen(first) == 1 && isEmpty(lexer.charAt(size))
}

func (lexer *Lexer) continueScalar(offset int) int {
	char := lexer.at(offset)
	if lexer.indentNext > 0 {
		indent := 0
		for char == ' ' {
			indent++
			char = lexer.at(indent + offset)
		}
		if char == '\r' {
			next := lexer.at(indent + offset + 1)
			if next == '\n' || (next == noChar && !lexer.atEnd) {
				return offset + indent + 1
			}
		}
		if char == '\n' || indent >= lexer.indentNext || (char == noChar && !lexer.atEnd) {
			return offset + indent
		}
		return -1
	}
	if char == '-' || char == '.' {
		dashes := lexer.substr(offset, 3)
		if (dashes == "---" || dashes == "...") && isEmpty(lexer.at(offset+3)) {
			return -1
		}
	}
	return offset
}

// getLine returns the current line without its line ending; ok is false for the JS `null` (the line is
// not complete yet).
func (lexer *Lexer) getLine() (string, bool) {
	end := lexer.lineEndPos
	if !lexer.lineEndKnown || (end != -1 && end < lexer.pos) {
		end = -1
		if lexer.pos <= len(lexer.buffer) {
			if found := strings.IndexByte(lexer.buffer[lexer.pos:], '\n'); found != -1 {
				end = lexer.pos + found
			}
		}
		lexer.lineEndPos = end
		lexer.lineEndKnown = true
	}
	if end == -1 {
		if lexer.atEnd {
			return jsSubstring(lexer.buffer, lexer.pos, len(lexer.buffer)), true
		}
		return "", false
	}
	if lexer.at(end-1) == '\r' {
		end--
	}
	return jsSubstring(lexer.buffer, lexer.pos, end), true
}

func (lexer *Lexer) hasChars(n int) bool {
	return lexer.pos+n <= len(lexer.buffer)
}

func (lexer *Lexer) setNext(state lexerState) lexerState {
	lexer.buffer = jsSubstring(lexer.buffer, lexer.pos, len(lexer.buffer))
	lexer.pos = 0
	lexer.lineEndKnown = false
	lexer.next = state
	return stateNone
}

// substr is `buffer.substr(start, n)`.
func (lexer *Lexer) substr(start int, n int) string {
	if start >= len(lexer.buffer) || n <= 0 {
		return ""
	}
	return lexer.buffer[start:min(start+n, len(lexer.buffer))]
}

func (lexer *Lexer) peek(n int) string {
	return lexer.substr(lexer.pos, n)
}

func (lexer *Lexer) parseNext(next lexerState) lexerState {
	switch next {
	case stateStream:
		return lexer.parseStream()
	case stateLineStart:
		return lexer.parseLineStart()
	case stateBlockStart:
		return lexer.parseBlockStart()
	case stateDoc:
		return lexer.parseDocument()
	case stateFlow:
		return lexer.parseFlowCollection()
	case stateQuotedScalar:
		return lexer.parseQuotedScalar()
	case stateBlockScalar:
		return lexer.parseBlockScalar()
	case statePlainScalar:
		return lexer.parsePlainScalar()
	}
	return stateNone
}

func (lexer *Lexer) parseStream() lexerState {
	line, complete := lexer.getLine()
	if !complete {
		return lexer.setNext(stateStream)
	}
	if strings.HasPrefix(line, BOM) {
		// The byte order mark is one UTF-16 unit and three bytes.
		lexer.pushCount(len(BOM))
		line = line[len(BOM):]
	}
	if len(line) > 0 && line[0] == '%' {
		directiveEnd := len(line)
		commentStart := strings.IndexByte(line, '#')
		for commentStart != -1 {
			if commentStart > 0 && (line[commentStart-1] == ' ' || line[commentStart-1] == '\t') {
				directiveEnd = commentStart - 1
				break
			}
			next := strings.IndexByte(line[commentStart+1:], '#')
			if next == -1 {
				commentStart = -1
			} else {
				commentStart += 1 + next
			}
		}
		for directiveEnd > 0 && (line[directiveEnd-1] == ' ' || line[directiveEnd-1] == '\t') {
			directiveEnd--
		}
		consumed := lexer.pushCount(directiveEnd)
		consumed += lexer.pushSpaces(true)
		lexer.pushCount(len(line) - consumed) // possible comment
		// The TypeScript calls this.pushNewline() without `yield*`: the generator never runs, so no
		// newline is emitted here (the next round of the stream state emits it).
		return stateStream
	}
	if lexer.atLineEnd() {
		spaces := lexer.pushSpaces(true)
		lexer.pushCount(len(line) - spaces)
		lexer.pushNewline()
		return stateStream
	}
	lexer.emit(DOCUMENT)
	return lexer.parseLineStart()
}

func (lexer *Lexer) parseLineStart() lexerState {
	char := lexer.charAt(0)
	if char == noChar && !lexer.atEnd {
		return lexer.setNext(stateLineStart)
	}
	if char == '-' || char == '.' {
		if !lexer.atEnd && !lexer.hasChars(4) {
			return lexer.setNext(stateLineStart)
		}
		marker := lexer.peek(3)
		if (marker == "---" || marker == "...") && isEmpty(lexer.charAt(3)) {
			lexer.pushCount(3)
			lexer.indentValue = 0
			lexer.indentNext = 0
			if marker == "---" {
				return stateDoc
			}
			return stateStream
		}
	}
	lexer.indentValue = lexer.pushSpaces(false)
	if lexer.indentNext > lexer.indentValue && !lexer.secondUnitIsEmpty() {
		lexer.indentNext = lexer.indentValue
	}
	return lexer.parseBlockStart()
}

func (lexer *Lexer) parseBlockStart() lexerState {
	// The TypeScript destructures peek(2) by code point; only ASCII indicators matter here, so bytes do.
	firstChar := lexer.charAt(0)
	secondChar := lexer.charAt(1)
	if secondChar == noChar && !lexer.atEnd {
		return lexer.setNext(stateBlockStart)
	}
	if (firstChar == '-' || firstChar == '?' || firstChar == ':') && isEmpty(secondChar) {
		consumed := lexer.pushCount(1)
		consumed += lexer.pushSpaces(true)
		lexer.indentNext = lexer.indentValue + 1
		lexer.indentValue += consumed
		return stateBlockStart
	}
	return stateDoc
}

func lineChar(line string, index int) int {
	if index < 0 || index >= len(line) {
		return noChar
	}
	return int(line[index])
}

func (lexer *Lexer) parseDocument() lexerState {
	lexer.pushSpaces(true)
	line, complete := lexer.getLine()
	if !complete {
		return lexer.setNext(stateDoc)
	}
	n := lexer.pushIndicators()
	switch lineChar(line, n) {
	case '#', noChar:
		if lineChar(line, n) == '#' {
			lexer.pushCount(len(line) - n)
		}
		lexer.pushNewline()
		return lexer.parseLineStart()
	case '{', '[':
		lexer.pushCount(1)
		lexer.flowKey = false
		lexer.flowLevel = 1
		return stateFlow
	case '}', ']':
		// this is an error
		lexer.pushCount(1)
		return stateDoc
	case '*':
		lexer.pushUntil(isNotAnchorChar)
		return stateDoc
	case '"', '\'':
		return lexer.parseQuotedScalar()
	case '|', '>':
		n += lexer.parseBlockScalarHeader()
		n += lexer.pushSpaces(true)
		lexer.pushCount(len(line) - n)
		lexer.pushNewline()
		return lexer.parseBlockScalar()
	default:
		return lexer.parsePlainScalar()
	}
}

func (lexer *Lexer) parseFlowCollection() lexerState {
	var newlines, spaces int
	indent := -1
	for {
		newlines = lexer.pushNewline()
		if newlines > 0 {
			spaces = lexer.pushSpaces(false)
			indent = spaces
			lexer.indentValue = spaces
		} else {
			spaces = 0
		}
		spaces += lexer.pushSpaces(true)
		if newlines+spaces <= 0 {
			break
		}
	}
	line, complete := lexer.getLine()
	if !complete {
		return lexer.setNext(stateFlow)
	}
	if (indent != -1 && indent < lexer.indentNext && lineChar(line, 0) != '#') ||
		(indent == 0 &&
			(strings.HasPrefix(line, "---") || strings.HasPrefix(line, "...")) &&
			isEmpty(lineChar(line, 3))) {
		// Allowing for the terminal ] or } at the same (rather than greater)
		// indent level as the initial [ or { is technically invalid, but
		// failing here would be surprising to users.
		atFlowEndMarker := indent == lexer.indentNext-1 &&
			lexer.flowLevel == 1 &&
			(lineChar(line, 0) == ']' || lineChar(line, 0) == '}')
		if !atFlowEndMarker {
			// this is an error
			lexer.flowLevel = 0
			lexer.emit(FLOWEND)
			return lexer.parseLineStart()
		}
	}
	n := 0
	for lineChar(line, n) == ',' {
		n += lexer.pushCount(1)
		n += lexer.pushSpaces(true)
		lexer.flowKey = false
	}
	n += lexer.pushIndicators()
	switch lineChar(line, n) {
	case noChar:
		return stateFlow
	case '#':
		lexer.pushCount(len(line) - n)
		return stateFlow
	case '{', '[':
		lexer.pushCount(1)
		lexer.flowKey = false
		lexer.flowLevel++
		return stateFlow
	case '}', ']':
		lexer.pushCount(1)
		lexer.flowKey = true
		lexer.flowLevel--
		if lexer.flowLevel != 0 {
			return stateFlow
		}
		return stateDoc
	case '*':
		lexer.pushUntil(isNotAnchorChar)
		return stateFlow
	case '"', '\'':
		lexer.flowKey = true
		return lexer.parseQuotedScalar()
	case ':':
		next := lexer.charAt(1)
		if lexer.flowKey || isEmpty(next) || next == ',' {
			lexer.flowKey = false
			lexer.pushCount(1)
			lexer.pushSpaces(true)
			return stateFlow
		}
		fallthrough
	default:
		lexer.flowKey = false
		return lexer.parsePlainScalar()
	}
}

// indexByteFrom is `buffer.indexOf(char, from)` for an ASCII character.
func indexByteFrom(text string, char byte, from int) int {
	if from < 0 {
		from = 0
	}
	if from >= len(text) {
		return -1
	}
	found := strings.IndexByte(text[from:], char)
	if found == -1 {
		return -1
	}
	return from + found
}

func (lexer *Lexer) parseQuotedScalar() lexerState {
	quote := byte(lexer.charAt(0))
	end := indexByteFrom(lexer.buffer, quote, lexer.pos+1)
	if quote == '\'' {
		for end != -1 && lexer.at(end+1) == '\'' {
			end = indexByteFrom(lexer.buffer, '\'', end+2)
		}
	} else {
		// double-quote
		for end != -1 {
			backslashes := 0
			for lexer.at(end-1-backslashes) == '\\' {
				backslashes++
			}
			if backslashes%2 == 0 {
				break
			}
			end = indexByteFrom(lexer.buffer, '"', end+1)
		}
	}
	// Only looking for newlines within the quotes. `substring(0, -1)` of the JS is the empty string.
	quoted := jsSubstring(lexer.buffer, 0, end)
	newline := indexByteFrom(quoted, '\n', lexer.pos)
	if newline != -1 {
		for newline != -1 {
			continued := lexer.continueScalar(newline + 1)
			if continued == -1 {
				break
			}
			newline = indexByteFrom(quoted, '\n', continued)
		}
		if newline != -1 {
			// this is an error caused by an unexpected unindent
			back := 1
			if newline >= 1 && quoted[newline-1] == '\r' {
				back = 2
			}
			end = newline - back
		}
	}
	if end == -1 {
		if !lexer.atEnd {
			return lexer.setNext(stateQuotedScalar)
		}
		end = len(lexer.buffer)
	}
	lexer.pushToIndex(end+1, false)
	if lexer.flowLevel != 0 {
		return stateFlow
	}
	return stateDoc
}

func (lexer *Lexer) parseBlockScalarHeader() int {
	lexer.blockScalarIndent = -1
	lexer.blockScalarKeep = false
	index := lexer.pos
	for {
		index++
		char := lexer.at(index)
		if char == '+' {
			lexer.blockScalarKeep = true
		} else if char > '0' && char <= '9' {
			lexer.blockScalarIndent = char - '0' - 1
		} else if char != '-' {
			break
		}
	}
	return lexer.pushUntil(func(char int) bool { return isEmpty(char) || char == '#' })
}

func (lexer *Lexer) parseBlockScalar() lexerState {
	newline := lexer.pos - 1 // may be -1 if lexer.pos === 0
	indent := 0
	char := noChar
scan:
	for index := lexer.pos; ; index++ {
		char = lexer.at(index)
		if char == noChar {
			break
		}
		switch char {
		case ' ':
			indent++
		case '\n':
			newline = index
			indent = 0
		case '\r':
			next := lexer.at(index + 1)
			if next == noChar && !lexer.atEnd {
				return lexer.setNext(stateBlockScalar)
			}
			if next != '\n' {
				break scan
			}
		default:
			break scan
		}
	}
	if char == noChar && !lexer.atEnd {
		return lexer.setNext(stateBlockScalar)
	}
	if indent >= lexer.indentNext {
		if lexer.blockScalarIndent == -1 {
			lexer.indentNext = indent
		} else {
			base := lexer.indentNext
			if base == 0 {
				base = 1
			}
			lexer.indentNext = lexer.blockScalarIndent + base
		}
		for {
			continued := lexer.continueScalar(newline + 1)
			if continued == -1 {
				break
			}
			newline = indexByteFrom(lexer.buffer, '\n', continued)
			if newline == -1 {
				break
			}
		}
		if newline == -1 {
			if !lexer.atEnd {
				return lexer.setNext(stateBlockScalar)
			}
			newline = len(lexer.buffer)
		}
	}
	// Trailing insufficiently indented tabs are invalid.
	// To catch that during parsing, we include them in the block scalar value.
	index := newline + 1
	char = lexer.at(index)
	for char == ' ' {
		index++
		char = lexer.at(index)
	}
	if char == '\t' {
		for char == '\t' || char == ' ' || char == '\r' || char == '\n' {
			index++
			char = lexer.at(index)
		}
		newline = index - 1
	} else if !lexer.blockScalarKeep {
		for {
			back := newline - 1
			backChar := lexer.at(back)
			if backChar == '\r' {
				back--
				backChar = lexer.at(back)
			}
			lastChar := back // Drop the line if last char not more indented
			for backChar == ' ' {
				back--
				backChar = lexer.at(back)
			}
			if backChar == '\n' && back >= lexer.pos && back+1+indent > lastChar {
				newline = back
			} else {
				break
			}
		}
	}
	lexer.emit(SCALAR)
	lexer.pushToIndex(newline+1, true)
	return lexer.parseLineStart()
}

func (lexer *Lexer) parsePlainScalar() lexerState {
	inFlow := lexer.flowLevel > 0
	end := lexer.pos - 1
	index := lexer.pos - 1
	var char int
	for {
		index++
		char = lexer.at(index)
		if char == noChar {
			break
		}
		if char == ':' {
			next := lexer.at(index + 1)
			if isEmpty(next) || (inFlow && isFlowIndicatorChar(next)) {
				break
			}
			end = index
		} else if isEmpty(char) {
			var more bool
			if index, end, more = lexer.plainScalarSpace(index, end, inFlow); !more {
				break
			}
		} else {
			if inFlow && isFlowIndicatorChar(char) {
				break
			}
			end = index
		}
	}
	if char == noChar && !lexer.atEnd {
		return lexer.setNext(statePlainScalar)
	}
	lexer.emit(SCALAR)
	lexer.pushToIndex(end+1, true)
	if inFlow {
		return stateFlow
	}
	return stateDoc
}

// plainScalarSpace reads the white space at index inside a plain scalar. It returns the index to go on from and
// the new end of the scalar; more is false when the scalar stops here.
func (lexer *Lexer) plainScalarSpace(index, end int, inFlow bool) (nextIndex, nextEnd int, more bool) {
	char := lexer.at(index)
	next := lexer.at(index + 1)
	if char == '\r' {
		if next == '\n' {
			index++
			char = '\n'
			next = lexer.at(index + 1)
		} else {
			end = index
		}
	}
	if next == '#' || (inFlow && isFlowIndicatorChar(next)) {
		return index, end, false
	}
	if char != '\n' {
		return index, end, true
	}
	continued := lexer.continueScalar(index + 1)
	if continued == -1 {
		return index, end, false
	}
	return max(index, continued-2), end, true // to advance, but still account for ' #'
}

func (lexer *Lexer) pushCount(n int) int {
	if n > 0 {
		lexer.emit(lexer.substr(lexer.pos, n))
		lexer.pos += n
		return n
	}
	return 0
}

func (lexer *Lexer) pushToIndex(index int, allowEmpty bool) int {
	text := jsSlice(lexer.buffer, lexer.pos, index)
	if text != "" {
		lexer.emit(text)
		lexer.pos += len(text)
		return len(text)
	}
	if allowEmpty {
		lexer.emit("")
	}
	return 0
}

func (lexer *Lexer) pushIndicators() int {
	n := 0
	for {
		switch lexer.charAt(0) {
		case '!':
			n += lexer.pushTag()
			n += lexer.pushSpaces(true)
			continue
		case '&':
			n += lexer.pushUntil(isNotAnchorChar)
			n += lexer.pushSpaces(true)
			continue
		case '-', '?', ':': // '-' is an error; '?' is an error outside flow collections
			inFlow := lexer.flowLevel > 0
			next := lexer.charAt(1)
			if isEmpty(next) || (inFlow && isFlowIndicatorChar(next)) {
				if !inFlow {
					lexer.indentNext = lexer.indentValue + 1
				} else if lexer.flowKey {
					lexer.flowKey = false
				}
				n += lexer.pushCount(1)
				n += lexer.pushSpaces(true)
				continue
			}
		}
		break
	}
	return n
}

func (lexer *Lexer) pushTag() int {
	if lexer.charAt(1) == '<' {
		index := lexer.pos + 2
		char := lexer.at(index)
		for !isEmpty(char) && char != '>' {
			index++
			char = lexer.at(index)
		}
		if char == '>' {
			return lexer.pushToIndex(index+1, false)
		}
		return lexer.pushToIndex(index, false)
	}
	index := lexer.pos + 1
	char := lexer.at(index)
	for char != noChar {
		if isTagChar(char) {
			index++
			char = lexer.at(index)
		} else if char == '%' && isHexDigit(lexer.at(index+1)) && isHexDigit(lexer.at(index+2)) {
			index += 3
			char = lexer.at(index)
		} else {
			break
		}
	}
	return lexer.pushToIndex(index, false)
}

func (lexer *Lexer) pushNewline() int {
	char := lexer.at(lexer.pos)
	if char == '\n' {
		return lexer.pushCount(1)
	}
	if char == '\r' && lexer.charAt(1) == '\n' {
		return lexer.pushCount(2)
	}
	return 0
}

func (lexer *Lexer) pushSpaces(allowTabs bool) int {
	index := lexer.pos
	for {
		char := lexer.at(index)
		if char == ' ' || (allowTabs && char == '\t') {
			index++
			continue
		}
		break
	}
	n := index - lexer.pos
	if n > 0 {
		lexer.emit(lexer.substr(lexer.pos, n))
		lexer.pos = index
	}
	return n
}

func (lexer *Lexer) pushUntil(test func(char int) bool) int {
	index := lexer.pos
	char := lexer.at(index)
	for !test(char) {
		index++
		char = lexer.at(index)
	}
	return lexer.pushToIndex(index, false)
}
