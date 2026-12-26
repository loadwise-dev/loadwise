// Port of node_modules/yaml/dist/compose/{resolve-block-scalar,resolve-flow-scalar}.js (npm yaml 2.9.1).
package yamlkit

import (
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// scalarResolution is what resolveBlockScalar and resolveFlowScalar return.
type scalarResolution struct {
	value   string
	typ     ScalarType
	comment string
	rng     [3]int
}

type blockScalarHeader struct {
	mode    byte
	indent  int
	chomp   byte
	comment string
	length  int
}

func resolveBlockScalar(ctx *composeContext, scalar *Token, onError errorHandler) scalarResolution {
	start := scalar.Offset
	header, ok := parseBlockScalarHeader(scalar, ctx.options.Strict, onError)
	if !ok {
		return scalarResolution{rng: [3]int{start, start, start}}
	}
	typ := ScalarBlockLiteral
	if header.mode == '>' {
		typ = ScalarBlockFolded
	}
	var lines [][2]string
	if scalar.Source != "" {
		lines = splitLines(scalar.Source)
	}
	// determine the end of content & start of chomping
	chompStart := len(lines)
	for index := len(lines) - 1; index >= 0; index-- {
		content := lines[index][1]
		if content == "" || content == "\r" {
			chompStart = index
		} else {
			break
		}
	}
	// shortcut for empty contents
	if chompStart == 0 {
		value := ""
		if header.chomp == '+' && len(lines) > 0 {
			value = strings.Repeat("\n", max(1, len(lines)-1))
		}
		end := start + header.length
		if scalar.Source != "" {
			end += UTF16Length(scalar.Source)
		}
		return scalarResolution{value: value, typ: typ, comment: header.comment, rng: [3]int{start, end, end}}
	}
	// find the indentation level to trim from start
	trimIndent := scalar.Indent + header.indent
	offset := scalar.Offset + header.length
	contentStart := 0
	for index := 0; index < chompStart; index++ {
		indent, content := lines[index][0], lines[index][1]
		if content == "" || content == "\r" {
			if header.indent == 0 && len(indent) > trimIndent {
				trimIndent = len(indent)
			}
		} else {
			if len(indent) < trimIndent {
				message := "Block scalars with more-indented leading empty lines must use an explicit indentation indicator"
				onError(offsetPos(offset+len(indent)), CodeMissingChar, message, false)
			}
			if header.indent == 0 {
				trimIndent = len(indent)
			}
			contentStart = index
			if trimIndent == 0 && !ctx.atRoot {
				onError(offsetPos(offset), CodeBadIndent, "Block scalar values in collections must be indented", false)
			}
			break
		}
		offset += len(indent) + UTF16Length(content) + 1
	}
	// include trailing more-indented empty lines in content
	for index := len(lines) - 1; index >= chompStart; index-- {
		if len(lines[index][0]) > trimIndent {
			chompStart = index + 1
		}
	}
	var value strings.Builder
	separator := ""
	prevMoreIndented := false
	// leading whitespace is kept intact
	for index := 0; index < contentStart; index++ {
		value.WriteString(sliceFrom(lines[index][0], trimIndent))
		value.WriteString("\n")
	}
	for index := contentStart; index < chompStart; index++ {
		indent, content := lines[index][0], lines[index][1]
		offset += len(indent) + UTF16Length(content) + 1
		crlf := strings.HasSuffix(content, "\r")
		if crlf {
			content = content[:len(content)-1]
		}
		/* istanbul ignore if already caught in lexer */
		if content != "" && len(indent) < trimIndent {
			source := "first line"
			if header.indent != 0 {
				source = "explicit indentation indicator"
			}
			message := "Block scalar lines must not be less indented than their " + source
			crlfWidth := 1
			if crlf {
				crlfWidth = 2
			}
			onError(offsetPos(offset-UTF16Length(content)-crlfWidth), CodeBadIndent, message, false)
			indent = ""
		}
		switch {
		case typ == ScalarBlockLiteral:
			value.WriteString(separator + sliceFrom(indent, trimIndent) + content)
			separator = "\n"
		case len(indent) > trimIndent || strings.HasPrefix(content, "\t"):
			// more-indented content within a folded block
			if separator == " " {
				separator = "\n"
			} else if !prevMoreIndented && separator == "\n" {
				separator = "\n\n"
			}
			value.WriteString(separator + sliceFrom(indent, trimIndent) + content)
			separator = "\n"
			prevMoreIndented = true
		case content == "":
			// empty line
			if separator == "\n" {
				value.WriteString("\n")
			} else {
				separator = "\n"
			}
		default:
			value.WriteString(separator + content)
			separator = " "
			prevMoreIndented = false
		}
	}
	switch header.chomp {
	case '-':
	case '+':
		for index := chompStart; index < len(lines); index++ {
			value.WriteString("\n" + sliceFrom(lines[index][0], trimIndent))
		}
		if !strings.HasSuffix(value.String(), "\n") {
			value.WriteString("\n")
		}
	default:
		value.WriteString("\n")
	}
	end := start + header.length + UTF16Length(scalar.Source)
	return scalarResolution{value: value.String(), typ: typ, comment: header.comment, rng: [3]int{start, end, end}}
}

// sliceFrom is `text.slice(start)` for an ASCII indentation string.
func sliceFrom(text string, start int) string {
	if start >= len(text) {
		return ""
	}
	return text[start:]
}

func parseBlockScalarHeader(scalar *Token, strict bool, onError errorHandler) (blockScalarHeader, bool) {
	/* istanbul ignore if should not happen */
	if len(scalar.Props) == 0 || scalar.Props[0].Type != TypeBlockScalarHeader {
		onError(offsetPos(scalar.Offset), CodeImpossible, "Block scalar header not found", false)
		return blockScalarHeader{}, false
	}
	source := scalar.Props[0].Source
	units := utf16.Encode([]rune(source))
	mode := source[0]
	indent := 0
	var chomp byte
	errorAt := -1
	for index := 1; index < len(units); index++ {
		character := units[index]
		if chomp == 0 && (character == '-' || character == '+') {
			chomp = byte(character)
			continue
		}
		digit := 0
		if character >= '1' && character <= '9' {
			digit = int(character - '0')
		}
		if indent == 0 && digit != 0 {
			indent = digit
		} else if errorAt == -1 {
			errorAt = scalar.Offset + index
		}
	}
	if errorAt != -1 {
		onError(offsetPos(errorAt), CodeUnexpectedToken, "Block scalar header includes extra characters: "+source, false)
	}
	hasSpace := false
	comment := ""
	length := len(units)
	for index := 1; index < len(scalar.Props); index++ {
		token := scalar.Props[index]
		switch token.Type {
		case TypeSpace:
			hasSpace = true
			length += UTF16Length(token.Source)
		case TypeNewline:
			length += UTF16Length(token.Source)
		case TypeComment:
			if strict && !hasSpace {
				onError(tokenPos(token), CodeMissingChar, "Comments must be separated from other tokens by white space characters", false)
			}
			length += UTF16Length(token.Source)
			comment = token.Source[1:]
		case TypeError:
			onError(tokenPos(token), CodeUnexpectedToken, token.Message, false)
			length += UTF16Length(token.Source)
		default:
			onError(tokenPos(token), CodeUnexpectedToken, "Unexpected token in block scalar header: "+string(token.Type), false)
			length += UTF16Length(token.Source)
		}
	}
	return blockScalarHeader{mode: mode, indent: indent, chomp: chomp, comment: comment, length: length}, true
}

// splitLines returns the lines of source as `[indent, content]`.
func splitLines(source string) [][2]string {
	pieces := strings.Split(source, "\n")
	first := pieces[0]
	leading := len(first) - len(strings.TrimLeft(first, " "))
	lines := [][2]string{{first[:leading], first[leading:]}}
	for _, piece := range pieces[1:] {
		indent := len(piece) - len(strings.TrimLeft(piece, " "))
		lines = append(lines, [2]string{piece[:indent], piece[indent:]})
	}
	return lines
}

func resolveFlowScalar(scalar *Token, strict bool, onError errorHandler) scalarResolution {
	offset := scalar.Offset
	source := scalar.Source
	reportAt := func(relative int, code ErrorCode, message string) {
		onError(offsetPos(offset+relative), code, message, false)
	}
	var typ ScalarType
	var value string
	switch scalar.Type {
	case TypeScalar:
		typ = ScalarPlain
		value = plainValue(source, reportAt)
	case TypeSingleQuoted:
		typ = ScalarQuoteSingle
		value = singleQuotedValue(source, reportAt)
	case TypeDoubleQuoted:
		typ = ScalarQuoteDouble
		value = doubleQuotedValue(source, reportAt)
	default:
		/* istanbul ignore next should not happen */
		onError(tokenPos(scalar), CodeUnexpectedToken, "Expected a flow scalar value, but found: "+string(scalar.Type), false)
		end := offset + UTF16Length(source)
		return scalarResolution{rng: [3]int{offset, end, end}}
	}
	valueEnd := offset + UTF16Length(source)
	comment, end := resolveEnd(scalar.End, valueEnd, strict, onError)
	return scalarResolution{value: value, typ: typ, comment: comment, rng: [3]int{offset, valueEnd, end}}
}

func plainValue(source string, onError func(int, ErrorCode, string)) string {
	badChar := ""
	first := byte(0)
	if source != "" {
		first = source[0]
	}
	switch first {
	case '\t':
		badChar = "a tab character"
	case ',':
		badChar = "flow indicator character ,"
	case '%':
		badChar = "directive indicator character %"
	case '|', '>':
		badChar = "block scalar indicator " + source[:1]
	case '@', '`':
		badChar = "reserved character " + source[:1]
	}
	if badChar != "" {
		onError(0, CodeBadScalarStart, "Plain value cannot start with "+badChar)
	}
	return unfoldLines(source)
}

func singleQuotedValue(source string, onError func(int, ErrorCode, string)) string {
	length := UTF16Length(source)
	if source[len(source)-1] != '\'' || length == 1 {
		onError(length, CodeMissingChar, "Missing closing 'quote")
	}
	return strings.ReplaceAll(unfoldLines(jskit.Slice(source, 1, -1)), "''", "'")
}

// unfoldLines is `unfoldLines(source)`: line folding of the flow scalars.
func unfoldLines(source string) string {
	position := 0
	// nextLine is `/(.*?)\r?\n/sy` at position: the text of the line without its break.
	nextLine := func() (string, bool) {
		newline := strings.IndexByte(source[position:], '\n')
		if newline < 0 {
			return "", false
		}
		line := source[position : position+newline]
		position += newline + 1
		return strings.TrimSuffix(line, "\r"), true
	}
	first, found := nextLine()
	if !found {
		return source
	}
	var result strings.Builder
	result.WriteString(strings.TrimRight(first, " \t"))
	separator := " "
	for {
		line, more := nextLine()
		if !more {
			break
		}
		trimmed := strings.Trim(line, " \t")
		if trimmed == "" {
			if separator == "\n" {
				result.WriteString(separator)
			} else {
				separator = "\n"
			}
		} else {
			result.WriteString(separator + trimmed)
			separator = " "
		}
	}
	last := strings.TrimLeft(source[position:], " \t")
	return result.String() + separator + last
}

var doubleQuotedEscapes = map[uint16]string{
	'0': "\x00", 'a': "\x07", 'b': "\b", 'e': "\x1b", 'f': "\f", 'n': "\n", 'r': "\r", 't': "\t", 'v': "\v",
	'N': "\u0085", '_': "\u00a0", 'L': "\u2028", 'P': "\u2029", ' ': " ", '"': "\"", '/': "/", '\\': "\\", '\t': "\t",
}

const noUnit = -1

func doubleQuotedValue(source string, onError func(int, ErrorCode, string)) string {
	units := utf16.Encode([]rune(source))
	unitAt := func(index int) int {
		if index < 0 || index >= len(units) {
			return noUnit
		}
		return int(units[index])
	}
	substr := func(start, length int) []uint16 {
		if start < 0 {
			start = max(len(units)+start, 0)
		}
		if start >= len(units) {
			return nil
		}
		return units[start:min(start+length, len(units))]
	}
	result := make([]uint16, 0, len(units))
	for index := 1; index < len(units)-1; index++ {
		character := unitAt(index)
		switch {
		case character == '\r' && unitAt(index+1) == '\n':
			continue
		case character == '\n':
			fold, offset := foldNewline(unitAt, index)
			result = append(result, fold...)
			index = offset
		case character == '\\':
			index++
			next := unitAt(index)
			if next != noUnit {
				if escape, known := doubleQuotedEscapes[uint16(next)]; known {
					result = append(result, utf16.Encode([]rune(escape))...)
					continue
				}
			}
			switch {
			case next == '\n':
				// skip escaped newlines, but still trim the following line
				next = unitAt(index + 1)
				for next == ' ' || next == '\t' {
					index++
					next = unitAt(index + 1)
				}
			case next == '\r' && unitAt(index+1) == '\n':
				// skip escaped CRLF newlines, but still trim the following line
				index++
				next = unitAt(index + 1)
				for next == ' ' || next == '\t' {
					index++
					next = unitAt(index + 1)
				}
			case next == 'x' || next == 'u' || next == 'U':
				length := 2
				if next == 'u' {
					length = 4
				} else if next == 'U' {
					length = 8
				}
				result = append(result, parseCharCode(units, index+1, length, onError)...)
				index += length
			default:
				raw := substr(index-1, 2)
				onError(index-1, CodeBadDQEscape, "Invalid escape sequence "+string(utf16.Decode(raw)))
				result = append(result, raw...)
			}
		case character == ' ' || character == '\t':
			// trim trailing whitespace
			whitespaceStart := index
			next := unitAt(index + 1)
			for next == ' ' || next == '\t' {
				index++
				next = unitAt(index + 1)
			}
			if next != '\n' && !(next == '\r' && unitAt(index+2) == '\n') {
				if index > whitespaceStart {
					result = append(result, units[whitespaceStart:index+1]...)
				} else {
					result = append(result, uint16(character))
				}
			}
		default:
			result = append(result, uint16(character))
		}
	}
	if last := unitAt(len(units) - 1); last != '"' || len(units) == 1 {
		onError(len(units), CodeMissingChar, "Missing closing \"quote")
	}
	return string(utf16.Decode(result))
}

// foldNewline folds a single newline into a space, multiple newlines to N - 1 newlines. It presumes the unit at
// offset is a newline.
func foldNewline(unitAt func(int) int, offset int) ([]uint16, int) {
	var fold []uint16
	character := unitAt(offset + 1)
	for character == ' ' || character == '\t' || character == '\n' || character == '\r' {
		if character == '\r' && unitAt(offset+2) != '\n' {
			break
		}
		if character == '\n' {
			fold = append(fold, '\n')
		}
		offset++
		character = unitAt(offset + 1)
	}
	if len(fold) == 0 {
		fold = []uint16{' '}
	}
	return fold, offset
}

// parseCharCode is `parseCharCode(source, offset, length, onError)`.
func parseCharCode(units []uint16, offset, length int, onError func(int, ErrorCode, string)) []uint16 {
	end := min(offset+length, len(units))
	hex := units[min(offset, len(units)):end]
	valid := len(hex) == length
	for _, unit := range hex {
		if !((unit >= '0' && unit <= '9') || (unit >= 'a' && unit <= 'f') || (unit >= 'A' && unit <= 'F')) {
			valid = false
		}
	}
	if valid {
		code, err := strconv.ParseUint(string(utf16.Decode(hex)), 16, 32)
		if err == nil && code <= 0x10FFFF {
			if code >= 0x10000 {
				high, low := utf16.EncodeRune(rune(code))
				return []uint16{uint16(high), uint16(low)}
			}
			return []uint16{uint16(code)}
		}
	}
	rawStart := max(offset-2, 0)
	raw := units[min(rawStart, len(units)):min(rawStart+length+2, len(units))]
	onError(offset-2, CodeBadDQEscape, "Invalid escape sequence "+string(utf16.Decode(raw)))
	return raw
}
