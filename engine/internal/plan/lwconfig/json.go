package lwconfig

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// jsonSyntaxError is the SyntaxError V8's JSON.parse throws, with V8's message text. Messages that name a position
// count it in UTF-16 units, as V8 does.
type jsonSyntaxError struct {
	message string
	// cause is jskit.ErrJSONTooDeep for a text nested past the limit, which JSON.parse would read.
	cause error
}

func (e *jsonSyntaxError) Error() string { return e.message }

func (e *jsonSyntaxError) Unwrap() error { return e.cause }

// parseJSON is JSON.parse: objects become *rule.Object (keys in insertion order, a repeated key keeps its first
// position and last value), arrays []any, numbers float64, and strings, booleans and null as themselves.
func parseJSON(text string) (any, error) {
	parser := &jsonParser{text: text}
	parser.skipSpace()
	value, err := parser.value()
	if err != nil {
		return nil, err
	}
	parser.skipSpace()
	if parser.at < len(text) {
		return nil, &jsonSyntaxError{message: "Unexpected non-whitespace character after JSON " + parser.location(parser.at)}
	}
	return value, nil
}

type jsonParser struct {
	text  string
	at    int
	depth int
}

// maxJSONDepth bounds the recursion: a file of millions of brackets overflows the stack, which ends the process.
const maxJSONDepth = 100_000

// nested reads the object or array at the cursor one level deeper.
func (p *jsonParser) nested(read func() (any, error)) (any, error) {
	if p.depth >= maxJSONDepth {
		return nil, &jsonSyntaxError{message: "Nesting is too deep in JSON " + p.location(p.at), cause: jskit.ErrJSONTooDeep}
	}
	p.depth++
	defer func() { p.depth-- }()
	return read()
}

func (p *jsonParser) skipSpace() {
	for p.at < len(p.text) {
		switch p.text[p.at] {
		case ' ', '\t', '\n', '\r':
			p.at++
		default:
			return
		}
	}
}

func (p *jsonParser) utf16Position(offset int) int {
	count := 0
	for _, character := range p.text[:offset] {
		count += utf16.RuneLen(character)
	}
	return count
}

// location is how V8 ends a positioned message: the position, its line and its column.
func (p *jsonParser) location(offset int) string {
	position := p.utf16Position(offset)
	lineStart := strings.LastIndexByte(p.text[:offset], '\n') + 1
	line := strings.Count(p.text[:offset], "\n") + 1
	column := position - p.utf16Position(lineStart) + 1
	return "at position " + strconv.Itoa(position) + " (line " + strconv.Itoa(line) + " column " + strconv.Itoa(column) + ")"
}

func (p *jsonParser) positioned(message string, offset int) error {
	return &jsonSyntaxError{message: message + " in JSON " + p.location(offset)}
}

// V8 quotes the whole text when it is shorter than minSourceLengthForContext UTF-16 units, otherwise up to
// maxContextCharacters units on each side of the token.
const (
	maxContextCharacters      = 10
	minSourceLengthForContext = maxContextCharacters*2 + 1
)

// unexpected is V8's report of a token where a value was expected: the end of the input, or a token message without a
// position (the caller then falls back to the TypeScript parser for the location).
func (p *jsonParser) unexpected() error {
	if p.at >= len(p.text) {
		return &jsonSyntaxError{message: "Unexpected end of JSON input"}
	}
	switch p.text {
	case "undefined", "NaN", "Infinity", "[object Object]":
		return &jsonSyntaxError{message: "\"" + p.text + "\" is not valid JSON"}
	}
	character, _ := utf8.DecodeRuneInString(p.text[p.at:])
	token := "Unexpected token '" + string(character) + "', "
	units := utf16.Encode([]rune(p.text))
	if len(units) < minSourceLengthForContext {
		return &jsonSyntaxError{message: token + "\"" + p.text + "\" is not valid JSON"}
	}
	position := p.utf16Position(p.at)
	quote := func(start, end int) string { return string(utf16.Decode(units[start:end])) }
	switch {
	case position < maxContextCharacters:
		return &jsonSyntaxError{message: token + "\"" + quote(0, position+maxContextCharacters) + "\"... is not valid JSON"}
	case position < len(units)-maxContextCharacters:
		return &jsonSyntaxError{message: token + "...\"" +
			quote(position-maxContextCharacters, position+maxContextCharacters) + "\"... is not valid JSON"}
	}
	return &jsonSyntaxError{message: token + "...\"" + quote(position-maxContextCharacters, len(units)) + "\" is not valid JSON"}
}

func (p *jsonParser) value() (any, error) {
	if p.at >= len(p.text) {
		return nil, p.unexpected()
	}
	switch character := p.text[p.at]; {
	case character == '"':
		return p.string()
	case character == '{':
		return p.nested(p.object)
	case character == '[':
		return p.nested(p.array)
	case character == '-' || (character >= '0' && character <= '9'):
		return p.number()
	case character == 't':
		return true, p.literal("true")
	case character == 'f':
		return false, p.literal("false")
	case character == 'n':
		return nil, p.literal("null")
	}
	return nil, p.unexpected()
}

func (p *jsonParser) literal(word string) error {
	for index := 0; index < len(word); index++ {
		if p.at >= len(p.text) {
			return p.unexpected()
		}
		if p.text[p.at] != word[index] {
			return p.unexpected()
		}
		p.at++
	}
	return nil
}

func isDigit(character byte) bool { return character >= '0' && character <= '9' }

func (p *jsonParser) number() (any, error) {
	start := p.at
	if p.text[p.at] == '-' {
		p.at++
		if p.at >= len(p.text) || !isDigit(p.text[p.at]) {
			return nil, p.positioned("No number after minus sign", p.at)
		}
	}
	if p.text[p.at] == '0' {
		p.at++
		if p.at < len(p.text) && isDigit(p.text[p.at]) {
			return nil, p.positioned("Unexpected number", p.at)
		}
	} else {
		for p.at < len(p.text) && isDigit(p.text[p.at]) {
			p.at++
		}
	}
	if p.at < len(p.text) && p.text[p.at] == '.' {
		p.at++
		if p.at >= len(p.text) || !isDigit(p.text[p.at]) {
			return nil, p.positioned("Unterminated fractional number", p.at)
		}
		for p.at < len(p.text) && isDigit(p.text[p.at]) {
			p.at++
		}
	}
	if p.at < len(p.text) && (p.text[p.at] == 'e' || p.text[p.at] == 'E') {
		p.at++
		if p.at < len(p.text) && (p.text[p.at] == '+' || p.text[p.at] == '-') {
			p.at++
		}
		if p.at >= len(p.text) || !isDigit(p.text[p.at]) {
			return nil, p.positioned("Exponent part is missing a number", p.at)
		}
		for p.at < len(p.text) && isDigit(p.text[p.at]) {
			p.at++
		}
	}
	number, err := strconv.ParseFloat(p.text[start:p.at], 64)
	if err != nil && !math.IsInf(number, 0) {
		return nil, p.positioned("Unexpected number", start)
	}
	return number, nil
}

func hexValue(character byte) (rune, bool) {
	switch {
	case character >= '0' && character <= '9':
		return rune(character - '0'), true
	case character >= 'a' && character <= 'f':
		return rune(character-'a') + 10, true
	case character >= 'A' && character <= 'F':
		return rune(character-'A') + 10, true
	}
	return 0, false
}

func (p *jsonParser) string() (string, error) {
	p.at++
	var units []uint16
	for {
		if p.at >= len(p.text) {
			return "", p.positioned("Unterminated string", p.at)
		}
		character := p.text[p.at]
		switch {
		case character == '"':
			p.at++
			return string(utf16.Decode(units)), nil
		case character < 0x20:
			return "", p.positioned("Bad control character in string literal", p.at)
		case character == '\\':
			p.at++
			if p.at >= len(p.text) {
				return "", &jsonSyntaxError{message: "Unexpected end of JSON input"}
			}
			escaped := p.text[p.at]
			switch escaped {
			case '"', '\\', '/':
				units = append(units, uint16(escaped))
			case 'b':
				units = append(units, '\b')
			case 'f':
				units = append(units, '\f')
			case 'n':
				units = append(units, '\n')
			case 'r':
				units = append(units, '\r')
			case 't':
				units = append(units, '\t')
			case 'u':
				var code rune
				for digit := 1; digit <= 4; digit++ {
					if p.at+digit >= len(p.text) {
						return "", p.positioned("Bad Unicode escape", p.at+digit)
					}
					value, ok := hexValue(p.text[p.at+digit])
					if !ok {
						return "", p.positioned("Bad Unicode escape", p.at+digit)
					}
					code = code*16 + value
				}
				units = append(units, uint16(code))
				p.at += 4
			default:
				return "", p.positioned("Bad escaped character", p.at)
			}
			p.at++
		default:
			character, size := utf8.DecodeRuneInString(p.text[p.at:])
			units = utf16.AppendRune(units, character)
			p.at += size
		}
	}
}

func (p *jsonParser) object() (any, error) {
	p.at++
	object := rule.NewObject()
	for first := true; ; first = false {
		p.skipSpace()
		if first && p.at < len(p.text) && p.text[p.at] == '}' {
			p.at++
			return object, nil
		}
		if p.at >= len(p.text) || p.text[p.at] != '"' {
			if first {
				return nil, p.positioned("Expected property name or '}'", p.at)
			}
			return nil, p.positioned("Expected double-quoted property name", p.at)
		}
		key, err := p.string()
		if err != nil {
			return nil, err
		}
		p.skipSpace()
		if p.at >= len(p.text) || p.text[p.at] != ':' {
			return nil, p.positioned("Expected ':' after property name", p.at)
		}
		p.at++
		p.skipSpace()
		value, err := p.value()
		if err != nil {
			return nil, err
		}
		object.Set(key, value)
		p.skipSpace()
		if p.at < len(p.text) && p.text[p.at] == ',' {
			p.at++
			continue
		}
		if p.at < len(p.text) && p.text[p.at] == '}' {
			p.at++
			return object, nil
		}
		return nil, p.positioned("Expected ',' or '}' after property value", p.at)
	}
}

func (p *jsonParser) array() (any, error) {
	p.at++
	items := []any{}
	p.skipSpace()
	if p.at < len(p.text) && p.text[p.at] == ']' {
		p.at++
		return items, nil
	}
	for {
		p.skipSpace()
		value, err := p.value()
		if err != nil {
			return nil, err
		}
		items = append(items, value)
		p.skipSpace()
		if p.at < len(p.text) && p.text[p.at] == ',' {
			p.at++
			continue
		}
		if p.at < len(p.text) && p.text[p.at] == ']' {
			p.at++
			return items, nil
		}
		return nil, p.positioned("Expected ',' or ']' after array element", p.at)
	}
}

// isArrayIndex is whether a key is a canonical array index, which JavaScript lists before the other keys.
func isArrayIndex(key string) bool {
	if key == "" || (len(key) > 1 && key[0] == '0') {
		return false
	}
	number, err := strconv.ParseUint(key, 10, 32)
	return err == nil && number < math.MaxUint32
}

// ownKeys is Object.keys: array indices in ascending order, then the other keys in insertion order.
func ownKeys(object *rule.Object) []string {
	keys := object.Keys()
	var indices, others []string
	for _, key := range keys {
		if _, present := object.Get(key); !present {
			continue
		}
		if isArrayIndex(key) {
			indices = append(indices, key)
		} else {
			others = append(others, key)
		}
	}
	if len(indices) == 0 {
		return others
	}
	sort.Slice(indices, func(i, j int) bool {
		left, _ := strconv.ParseUint(indices[i], 10, 32)
		right, _ := strconv.ParseUint(indices[j], 10, 32)
		return left < right
	})
	return append(indices, others...)
}

// ordered rebuilds an object with the key order JavaScript gives it, so JSON output matches JSON.stringify.
func ordered(value any) any {
	switch typed := value.(type) {
	case *rule.Object:
		result := rule.NewObject()
		for _, key := range ownKeys(typed) {
			item, _ := typed.Get(key)
			result.Set(key, ordered(item))
		}
		return result
	case []any:
		items := make([]any, len(typed))
		for index, item := range typed {
			items[index] = ordered(item)
		}
		return items
	}
	return value
}

func asObject(value any) (*rule.Object, bool) {
	object, ok := value.(*rule.Object)
	return object, ok && object != nil
}

func hasOwn(object *rule.Object, key string) bool {
	_, present := object.Get(key)
	return present
}

func get(object *rule.Object, key string) any {
	value, _ := object.Get(key)
	return value
}

// jsString is String(value) for a parsed JSON value, as a template literal prints it.
func jsString(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case string:
		return typed
	case bool:
		return strconv.FormatBool(typed)
	case float64:
		return jsNumber(typed)
	case []any:
		parts := make([]string, len(typed))
		for index, item := range typed {
			if item != nil {
				parts[index] = jsString(item)
			}
		}
		return strings.Join(parts, ",")
	}
	return "[object Object]"
}

// jsNumber is Number.prototype.toString for the values a config can hold.
func jsNumber(number float64) string {
	if math.IsInf(number, 1) {
		return "Infinity"
	}
	if math.IsInf(number, -1) {
		return "-Infinity"
	}
	if number == 0 {
		return "0"
	}
	absolute := math.Abs(number)
	if absolute >= 1e21 || absolute < 1e-6 {
		text := strconv.FormatFloat(number, 'e', -1, 64)
		mantissa, exponent, _ := strings.Cut(text, "e")
		if exponent[0] == '+' || exponent[0] == '-' {
			sign := exponent[:1]
			exponent = strings.TrimLeft(exponent[1:], "0")
			return mantissa + "e" + sign + exponent
		}
		return text
	}
	return strconv.FormatFloat(number, 'f', -1, 64)
}
