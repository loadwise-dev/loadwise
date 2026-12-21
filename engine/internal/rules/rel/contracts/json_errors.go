// The messages of V8's JSON.parse, which cli.ts prints for a document it cannot read. The scanner follows
// plan/lwconfig/json.go without building values.
package contracts

import (
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// V8 quotes the whole text when it is shorter than minSourceLengthForContext UTF-16 units, otherwise up to
// maxContextCharacters units on each side of the token.
const (
	maxContextCharacters      = 10
	minSourceLengthForContext = maxContextCharacters*2 + 1
)

type jsonChecker struct {
	text string
	at   int
}

// checkJSON is nil for a text JSON.parse accepts, and its SyntaxError message otherwise.
func checkJSON(text string) (err error) {
	defer recoverContractError(&err)
	checker := &jsonChecker{text: text}
	checker.space()
	checker.value(0)
	checker.space()
	if checker.at < len(text) {
		checker.fail("Unexpected non-whitespace character after JSON " + checker.location(checker.at))
	}
	return nil
}

func (c *jsonChecker) fail(message string) {
	panic(contractError{message: message})
}

func (c *jsonChecker) space() {
	for c.at < len(c.text) {
		switch c.text[c.at] {
		case ' ', '\t', '\n', '\r':
			c.at++
		default:
			return
		}
	}
}

// location counts a lone \r, a \n and a \r\n each as one line break, as V8 does.
func (c *jsonChecker) location(offset int) string {
	before := c.text[:offset]
	line, lineStart := 1, 0
	for index := 0; index < len(before); index++ {
		if before[index] == '\n' || (before[index] == '\r' && (index+1 >= len(c.text) || c.text[index+1] != '\n')) {
			line++
			lineStart = index + 1
		}
	}
	position := utf16Length(before)
	column := position - utf16Length(before[:lineStart]) + 1
	return "at position " + strconv.Itoa(position) + " (line " + strconv.Itoa(line) + " column " + strconv.Itoa(column) + ")"
}

func (c *jsonChecker) positioned(message string, offset int) {
	c.fail(message + " in JSON " + c.location(min(offset, len(c.text))))
}

func (c *jsonChecker) unexpected() {
	if c.at >= len(c.text) {
		c.fail("Unexpected end of JSON input")
	}
	switch c.text {
	case "undefined", "NaN", "Infinity", "[object Object]":
		c.fail("\"" + c.text + "\" is not valid JSON")
	}
	units := utf16.Encode([]rune(c.text))
	position := utf16Length(c.text[:c.at])
	quote := func(start, end int) string { return string(utf16.Decode(units[start:end])) }
	token := "Unexpected token '" + quote(position, position+1) + "', "
	switch {
	case len(units) < minSourceLengthForContext:
		c.fail(token + "\"" + c.text + "\" is not valid JSON")
	case position < maxContextCharacters:
		c.fail(token + "\"" + quote(0, position+maxContextCharacters) + "\"... is not valid JSON")
	case position < len(units)-maxContextCharacters:
		c.fail(token + "...\"" + quote(position-maxContextCharacters, position+maxContextCharacters) + "\"... is not valid JSON")
	}
	c.fail(token + "...\"" + quote(position-maxContextCharacters, len(units)) + "\" is not valid JSON")
}

func (c *jsonChecker) value(depth int) {
	checkNesting(depth)
	if c.at >= len(c.text) {
		c.unexpected()
	}
	switch character := c.text[c.at]; {
	case character == '"':
		c.string()
	case character == '{':
		c.object(depth)
	case character == '[':
		c.array(depth)
	case character == '-' || isDigit(character):
		c.number()
	case character == 't':
		c.literal("true")
	case character == 'f':
		c.literal("false")
	case character == 'n':
		c.literal("null")
	default:
		c.unexpected()
	}
}

func (c *jsonChecker) literal(word string) {
	for index := 0; index < len(word); index++ {
		if c.at >= len(c.text) || c.text[c.at] != word[index] {
			// V8 names a string or number that cuts a literal short.
			if c.at < len(c.text) && c.text[c.at] == '"' {
				c.positioned("Unexpected string", c.at)
			}
			if c.at < len(c.text) && (c.text[c.at] == '-' || isDigit(c.text[c.at])) {
				c.positioned("Unexpected number", c.at)
			}
			c.unexpected()
		}
		c.at++
	}
}

func (c *jsonChecker) digits(missing string) {
	if c.at >= len(c.text) || !isDigit(c.text[c.at]) {
		c.positioned(missing, c.at)
	}
	for c.at < len(c.text) && isDigit(c.text[c.at]) {
		c.at++
	}
}

func (c *jsonChecker) accept(characters string) bool {
	if c.at < len(c.text) && strings.IndexByte(characters, c.text[c.at]) >= 0 {
		c.at++
		return true
	}
	return false
}

func (c *jsonChecker) number() {
	c.accept("-")
	if c.accept("0") {
		if c.at < len(c.text) && isDigit(c.text[c.at]) {
			c.positioned("Unexpected number", c.at)
		}
	} else {
		c.digits("No number after minus sign")
	}
	if c.accept(".") {
		c.digits("Unterminated fractional number")
	}
	if c.accept("eE") {
		c.accept("+-")
		c.digits("Exponent part is missing a number")
	}
}

func (c *jsonChecker) string() {
	c.at++
	for {
		if c.at >= len(c.text) {
			c.positioned("Unterminated string", c.at)
		}
		switch character := c.text[c.at]; {
		case character == '"':
			c.at++
			return
		case character < 0x20:
			c.positioned("Bad control character in string literal", c.at)
		case character == '\\':
			c.escape()
		default:
			_, size := utf8.DecodeRuneInString(c.text[c.at:])
			c.at += size
		}
	}
}

func (c *jsonChecker) escape() {
	c.at++
	if c.at >= len(c.text) {
		c.fail("Unexpected end of JSON input")
	}
	switch c.text[c.at] {
	case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
		c.at++
	case 'u':
		for digit := 1; digit <= 4; digit++ {
			if c.at+digit >= len(c.text) || !strings.ContainsRune("0123456789abcdefABCDEF", rune(c.text[c.at+digit])) {
				c.positioned("Bad Unicode escape", c.at+digit)
			}
		}
		c.at += 5
	default:
		// V8 reports a character past Latin-1 as a token, not as an escape.
		if character, _ := utf8.DecodeRuneInString(c.text[c.at:]); character > 0xff {
			c.unexpected()
		}
		c.positioned("Bad escaped character", c.at)
	}
}

func (c *jsonChecker) object(depth int) {
	c.at++
	for first := true; ; first = false {
		c.space()
		if first && c.accept("}") {
			return
		}
		if c.at >= len(c.text) || c.text[c.at] != '"' {
			if first {
				c.positioned("Expected property name or '}'", c.at)
			}
			c.positioned("Expected double-quoted property name", c.at)
		}
		c.string()
		c.space()
		if !c.accept(":") {
			c.positioned("Expected ':' after property name", c.at)
		}
		c.space()
		c.value(depth + 1)
		c.space()
		if c.accept("}") {
			return
		}
		if !c.accept(",") {
			c.positioned("Expected ',' or '}' after property value", c.at)
		}
	}
}

func (c *jsonChecker) array(depth int) {
	c.at++
	c.space()
	if c.accept("]") {
		return
	}
	for {
		c.space()
		c.value(depth + 1)
		c.space()
		if c.accept("]") {
			return
		}
		if !c.accept(",") {
			c.positioned("Expected ',' or ']' after array element", c.at)
		}
	}
}
