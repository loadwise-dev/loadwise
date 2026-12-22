package tsconfig

import (
	"strconv"
	"strings"
	"unicode/utf16"
)

type jsonKind int

const (
	kindObject jsonKind = iota
	kindArray
	kindString
	kindNumber
	kindTrue
	kindFalse
	kindNull
	// kindOther is any other expression, such as an identifier, which a config cannot hold.
	kindOther
)

// jsonNode is an expression of a parsed config with its span in UTF-16 code units, comments and whitespace
// excluded, which is the span TypeScript reports a diagnostic on.
type jsonNode struct {
	kind         jsonKind
	start, end   int
	text         string
	number       float64
	doubleQuoted bool
	properties   []*jsonProperty
	elements     []*jsonNode
}

// jsonProperty is a property assignment. A nil name stands for a computed or missing name.
type jsonProperty struct {
	name     *jsonNode
	value    *jsonNode
	question *jsonNode
	// notAssignment marks a shorthand or method member, which TypeScript reports as "Property assignment expected."
	notAssignment bool
	start, end    int
}

// sourceFile is a parsed config file: its name as given, its text and its root expression.
type sourceFile struct {
	fileName    string
	units       []uint16
	root        *jsonNode
	diagnostics []*Diagnostic
	lineStarts  []int
}

type tokenKind int

const (
	tokenEnd tokenKind = iota
	tokenOpenBrace
	tokenCloseBrace
	tokenOpenBracket
	tokenCloseBracket
	tokenColon
	tokenComma
	tokenMinus
	tokenQuestion
	tokenString
	tokenNumber
	tokenIdentifier
	tokenUnknown
)

type jsonParser struct {
	file       *sourceFile
	units      []uint16
	position   int
	token      tokenKind
	tokenStart int
	tokenValue string
	quote      uint16
	number     float64
	lastEnd    int
	// openObjects and openArrays count the enclosing objects and arrays, whose closing bracket ends an inner list.
	openObjects, openArrays int
}

// parseJSONText parses config text as TypeScript's parseJsonText does for well-formed input, recovering from
// common syntax errors.
func parseJSONText(fileName, text string) *sourceFile {
	units := utf16.Encode([]rune(text))
	file := &sourceFile{fileName: fileName, units: units}
	parser := &jsonParser{file: file, units: units}
	if len(units) >= 2 && units[0] == '#' && units[1] == '!' {
		for parser.position < len(units) && !isLineBreak(units[parser.position]) {
			parser.position++
		}
	}
	parser.next()
	if parser.token == tokenEnd {
		return file
	}
	file.root = parser.parseValue()
	if parser.token != tokenEnd {
		parser.error(parser.tokenStart, parser.position-parser.tokenStart, diagnosticExpected, "EOF")
	}
	return file
}

func (parser *jsonParser) error(start, length int, message *message, arguments ...string) {
	if len(parser.file.diagnostics) > 0 && parser.file.diagnostics[len(parser.file.diagnostics)-1].Start == start {
		return
	}
	parser.file.diagnostics = append(parser.file.diagnostics, newFileDiagnostic(parser.file, start, length, message, arguments...))
}

// maxNesting bounds the recursion: a config of millions of brackets overflows the stack, which ends the process.
const maxNesting = 100_000

// skipTooDeep reports the value the parser will not descend into and reads nothing further.
func (parser *jsonParser) skipTooDeep() *jsonNode {
	start := parser.tokenStart
	parser.error(start, 1, diagnosticNestedTooDeep)
	parser.position = len(parser.units)
	parser.next()
	return &jsonNode{kind: kindOther, start: start, end: start}
}

func (parser *jsonParser) parseValue() *jsonNode {
	start := parser.tokenStart
	switch parser.token {
	case tokenOpenBrace:
		return parser.parseObject()
	case tokenOpenBracket:
		return parser.parseArray()
	case tokenString:
		node := &jsonNode{kind: kindString, start: start, text: parser.tokenValue, doubleQuoted: parser.quote == '"'}
		parser.next()
		node.end = parser.lastEnd
		return node
	case tokenNumber:
		node := &jsonNode{kind: kindNumber, start: start, number: parser.number, text: parser.tokenValue}
		parser.next()
		node.end = parser.lastEnd
		return node
	case tokenMinus:
		parser.next()
		if parser.token == tokenNumber {
			node := &jsonNode{kind: kindNumber, start: start, number: -parser.number}
			parser.next()
			node.end = parser.lastEnd
			return node
		}
		operand := parser.parseValue()
		return &jsonNode{kind: kindOther, start: start, end: operand.end}
	case tokenIdentifier:
		node := &jsonNode{start: start, text: parser.tokenValue}
		switch parser.tokenValue {
		case "true":
			node.kind = kindTrue
		case "false":
			node.kind = kindFalse
		case "null":
			node.kind = kindNull
		default:
			node.kind = kindOther
		}
		parser.next()
		node.end = parser.lastEnd
		return node
	}
	parser.error(parser.tokenStart, parser.position-parser.tokenStart, diagnosticExpressionExpected)
	node := &jsonNode{kind: kindOther, start: start, end: start}
	if parser.token != tokenEnd && parser.token != tokenCloseBrace && parser.token != tokenCloseBracket && parser.token != tokenComma {
		parser.next()
		node.end = parser.lastEnd
	}
	return node
}

func (parser *jsonParser) parseObject() *jsonNode {
	if parser.openObjects+parser.openArrays >= maxNesting {
		return parser.skipTooDeep()
	}
	node := &jsonNode{kind: kindObject, start: parser.tokenStart}
	parser.next()
	parser.openObjects++
	defer func() { parser.openObjects-- }()
	for parser.token != tokenCloseBrace && parser.token != tokenEnd {
		if parser.token == tokenCloseBracket && parser.openArrays > 0 {
			parser.error(parser.tokenStart, parser.position-parser.tokenStart, diagnosticPropertyAssignmentExpected)
			break
		}
		property := &jsonProperty{start: parser.tokenStart}
		switch parser.token {
		case tokenString, tokenNumber, tokenIdentifier:
			property.name = parser.parseValue()
			if property.name.kind == kindNumber {
				property.name.text = jsNumber(property.name.number)
			}
		case tokenOpenBracket:
			parser.parseArray()
		default:
			parser.error(parser.tokenStart, parser.position-parser.tokenStart, diagnosticPropertyAssignmentExpected)
			parser.next()
			continue
		}
		if parser.token == tokenQuestion {
			property.question = &jsonNode{start: parser.tokenStart, end: parser.position}
			parser.next()
		}
		if parser.token == tokenColon {
			parser.next()
			property.value = parser.parseValue()
		} else {
			property.notAssignment = true
			// TypeScript reads a bare name at the end of the text as a whole shorthand property.
			unfinishedShorthand := parser.token == tokenEnd && property.name != nil && property.name.kind == kindOther
			if parser.token != tokenComma && parser.token != tokenCloseBrace && !unfinishedShorthand {
				parser.error(parser.tokenStart, parser.position-parser.tokenStart, diagnosticExpected, ":")
				property.value = parser.parseValue()
				property.notAssignment = false
			}
		}
		property.end = parser.lastEnd
		node.properties = append(node.properties, property)
		if parser.token == tokenComma {
			parser.next()
		} else if parser.token != tokenCloseBrace && parser.token != tokenEnd {
			parser.error(parser.tokenStart, parser.position-parser.tokenStart, diagnosticExpected, ",")
		}
	}
	parser.expect(tokenCloseBrace, "}")
	node.end = parser.lastEnd
	return node
}

func (parser *jsonParser) parseArray() *jsonNode {
	if parser.openObjects+parser.openArrays >= maxNesting {
		return parser.skipTooDeep()
	}
	node := &jsonNode{kind: kindArray, start: parser.tokenStart}
	parser.next()
	parser.openArrays++
	defer func() { parser.openArrays-- }()
	for parser.token != tokenCloseBracket && parser.token != tokenEnd {
		if parser.token == tokenCloseBrace {
			parser.error(parser.tokenStart, parser.position-parser.tokenStart, diagnosticExpressionOrCommaExpected)
			if parser.openObjects > 0 {
				break
			}
			parser.next()
			continue
		}
		if parser.token == tokenComma {
			parser.error(parser.tokenStart, parser.position-parser.tokenStart, diagnosticExpressionExpected)
			parser.next()
			continue
		}
		node.elements = append(node.elements, parser.parseValue())
		if parser.token == tokenComma {
			parser.next()
		} else if parser.token != tokenCloseBracket && parser.token != tokenEnd {
			parser.error(parser.tokenStart, parser.position-parser.tokenStart, diagnosticExpected, ",")
		}
	}
	parser.expect(tokenCloseBracket, "]")
	node.end = parser.lastEnd
	return node
}

func (parser *jsonParser) expect(token tokenKind, text string) {
	if parser.token == token {
		parser.next()
		return
	}
	parser.error(parser.tokenStart, parser.position-parser.tokenStart, diagnosticExpected, text)
}

// next scans the following token, skipping whitespace and comments.
func (parser *jsonParser) next() {
	parser.lastEnd = parser.position
	units := parser.units
	for parser.position < len(units) {
		char := units[parser.position]
		switch {
		case isWhiteSpace(char) || isLineBreak(char):
			parser.position++
			continue
		case char == '/' && parser.position+1 < len(units) && units[parser.position+1] == '/':
			for parser.position < len(units) && !isLineBreak(units[parser.position]) {
				parser.position++
			}
			continue
		case char == '/' && parser.position+1 < len(units) && units[parser.position+1] == '*':
			start := parser.position
			parser.position += 2
			closed := false
			for parser.position < len(units) {
				if units[parser.position] == '*' && parser.position+1 < len(units) && units[parser.position+1] == '/' {
					parser.position += 2
					closed = true
					break
				}
				parser.position++
			}
			if !closed {
				parser.error(parser.position, 0, diagnosticAsteriskSlashExpected)
				_ = start
			}
			continue
		}
		break
	}
	parser.tokenStart = parser.position
	if parser.position >= len(units) {
		parser.token = tokenEnd
		return
	}
	char := units[parser.position]
	switch char {
	case '{':
		parser.single(tokenOpenBrace)
	case '}':
		parser.single(tokenCloseBrace)
	case '[':
		parser.single(tokenOpenBracket)
	case ']':
		parser.single(tokenCloseBracket)
	case ':':
		parser.single(tokenColon)
	case ',':
		parser.single(tokenComma)
	case '-':
		parser.single(tokenMinus)
	case '?':
		parser.single(tokenQuestion)
	case '"', '\'':
		parser.scanString(char)
	default:
		switch {
		case char >= '0' && char <= '9' || char == '.' && parser.position+1 < len(units) && isDigit(units[parser.position+1]):
			parser.scanNumber()
		case isIdentifierStart(char):
			for parser.position < len(units) && isIdentifierPart(units[parser.position]) {
				parser.position++
			}
			parser.token = tokenIdentifier
			parser.tokenValue = string(utf16.Decode(units[parser.tokenStart:parser.position]))
		default:
			parser.position++
			parser.error(parser.tokenStart, 1, diagnosticInvalidCharacter)
			parser.token = tokenUnknown
		}
	}
}

func (parser *jsonParser) single(token tokenKind) {
	parser.position++
	parser.token = token
}

func (parser *jsonParser) scanString(quote uint16) {
	units := parser.units
	parser.quote = quote
	parser.position++
	var value []uint16
	for {
		if parser.position >= len(units) || isLineBreak(units[parser.position]) {
			parser.error(parser.position, 0, diagnosticUnterminatedStringLiteral)
			break
		}
		char := units[parser.position]
		if char == quote {
			parser.position++
			break
		}
		if char != '\\' {
			value = append(value, char)
			parser.position++
			continue
		}
		parser.position++
		if parser.position >= len(units) {
			continue
		}
		escaped := units[parser.position]
		parser.position++
		switch escaped {
		case '0':
			value = append(value, 0)
		case 'b':
			value = append(value, '\b')
		case 't':
			value = append(value, '\t')
		case 'n':
			value = append(value, '\n')
		case 'v':
			value = append(value, '\v')
		case 'f':
			value = append(value, '\f')
		case 'r':
			value = append(value, '\r')
		case 'u':
			value = append(value, parser.scanUnicodeEscape()...)
		case 'x':
			value = append(value, parser.scanHexDigits(2)...)
		case '\r':
			if parser.position < len(units) && units[parser.position] == '\n' {
				parser.position++
			}
		case '\n', 0x2028, 0x2029:
		default:
			value = append(value, escaped)
		}
	}
	parser.token = tokenString
	parser.tokenValue = string(utf16.Decode(value))
}

func (parser *jsonParser) scanUnicodeEscape() []uint16 {
	units := parser.units
	if parser.position < len(units) && units[parser.position] == '{' {
		end := parser.position + 1
		for end < len(units) && isHexDigit(units[end]) {
			end++
		}
		if end < len(units) && units[end] == '}' && end > parser.position+1 {
			code, err := strconv.ParseUint(string(utf16.Decode(units[parser.position+1:end])), 16, 32)
			parser.position = end + 1
			if err == nil && code <= 0x10ffff {
				return utf16.Encode([]rune{rune(code)})
			}
		}
		parser.error(parser.position, 0, diagnosticHexadecimalDigitExpected)
		return nil
	}
	return parser.scanHexDigits(4)
}

func (parser *jsonParser) scanHexDigits(count int) []uint16 {
	units := parser.units
	end := parser.position + count
	if end > len(units) {
		parser.error(parser.position, 0, diagnosticHexadecimalDigitExpected)
		return nil
	}
	for index := parser.position; index < end; index++ {
		if !isHexDigit(units[index]) {
			parser.error(parser.position, 0, diagnosticHexadecimalDigitExpected)
			return nil
		}
	}
	code, _ := strconv.ParseUint(string(utf16.Decode(units[parser.position:end])), 16, 32)
	parser.position = end
	return []uint16{uint16(code)}
}

func (parser *jsonParser) scanNumber() {
	units := parser.units
	start := parser.position
	if units[start] == '0' && start+1 < len(units) {
		base := 0
		switch units[start+1] {
		case 'x', 'X':
			base = 16
		case 'b', 'B':
			base = 2
		case 'o', 'O':
			base = 8
		}
		if base != 0 {
			parser.position += 2
			digitsStart := parser.position
			for parser.position < len(units) && (isHexDigit(units[parser.position]) || units[parser.position] == '_') {
				parser.position++
			}
			digits := strings.ReplaceAll(string(utf16.Decode(units[digitsStart:parser.position])), "_", "")
			value, _ := strconv.ParseUint(digits, base, 64)
			parser.number = float64(value)
			parser.tokenValue = jsNumber(parser.number)
			parser.token = tokenNumber
			return
		}
	}
	for parser.position < len(units) && (isDigit(units[parser.position]) || units[parser.position] == '_') {
		parser.position++
	}
	if parser.position < len(units) && units[parser.position] == '.' {
		parser.position++
		for parser.position < len(units) && (isDigit(units[parser.position]) || units[parser.position] == '_') {
			parser.position++
		}
	}
	if parser.position < len(units) && (units[parser.position] == 'e' || units[parser.position] == 'E') {
		next := parser.position + 1
		if next < len(units) && (units[next] == '+' || units[next] == '-') {
			next++
		}
		if next < len(units) && isDigit(units[next]) {
			parser.position = next
			for parser.position < len(units) && isDigit(units[parser.position]) {
				parser.position++
			}
		}
	}
	if parser.position < len(units) && units[parser.position] == 'n' {
		parser.position++
	}
	text := strings.ReplaceAll(string(utf16.Decode(units[start:parser.position])), "_", "")
	text = strings.TrimSuffix(text, "n")
	parser.number, _ = strconv.ParseFloat(text, 64)
	parser.tokenValue = jsNumber(parser.number)
	parser.token = tokenNumber
}

func isDigit(char uint16) bool {
	return char >= '0' && char <= '9'
}

func isHexDigit(char uint16) bool {
	return isDigit(char) || char >= 'a' && char <= 'f' || char >= 'A' && char <= 'F'
}

func isIdentifierStart(char uint16) bool {
	return char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char == '$' || char == '_' || char > 0x7f && !isWhiteSpace(char) && !isLineBreak(char)
}

func isIdentifierPart(char uint16) bool {
	return isIdentifierStart(char) || isDigit(char)
}

// isWhiteSpace mirrors TypeScript's isWhiteSpaceSingleLine.
func isWhiteSpace(char uint16) bool {
	switch char {
	case ' ', '\t', '\v', '\f', 0xa0, 0x85, 0x1680, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return char >= 0x2000 && char <= 0x200b
}

func isLineBreak(char uint16) bool {
	return char == '\n' || char == '\r' || char == 0x2028 || char == 0x2029
}

// computeLineStarts mirrors TypeScript's computeLineStarts.
func (file *sourceFile) lineAndCharacter(position int) (int, int) {
	if file.lineStarts == nil {
		file.lineStarts = []int{0}
		units := file.units
		for index := 0; index < len(units); index++ {
			char := units[index]
			if char == '\r' && index+1 < len(units) && units[index+1] == '\n' {
				index++
			}
			if isLineBreak(char) {
				file.lineStarts = append(file.lineStarts, index+1)
			}
		}
	}
	line := 0
	for line+1 < len(file.lineStarts) && file.lineStarts[line+1] <= position {
		line++
	}
	return line, position - file.lineStarts[line]
}

// rootObject is TypeScript's getTsConfigObjectLiteralExpression.
func (file *sourceFile) rootObject() *jsonNode {
	if file == nil || file.root == nil || file.root.kind != kindObject {
		return nil
	}
	return file.root
}

// propertyName returns the text TypeScript uses as the key of a property, if it has one.
func (property *jsonProperty) propertyName() (string, bool) {
	if property.name == nil {
		return "", false
	}
	switch property.name.kind {
	case kindString, kindNumber:
		return property.name.text, true
	case kindTrue, kindFalse, kindNull, kindOther:
		return property.name.text, property.name.text != ""
	}
	return "", false
}
