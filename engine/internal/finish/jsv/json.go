package jsv

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// Stringify is JSON.stringify(value, null, indent) with indent spaces (0 for none). The second result is false where
// JavaScript returns undefined: for Undefined at the top.
func Stringify(value Value, indent int) (string, bool) {
	if IsUndefined(value) {
		return "", false
	}
	var out strings.Builder
	writer := jsonWriter{out: &out, indent: strings.Repeat(" ", min(max(indent, 0), 10))}
	writer.write(value, 0)
	return out.String(), true
}

// MustStringify is Stringify for a value known to serialize.
func MustStringify(value Value, indent int) string {
	text, _ := Stringify(value, indent)
	return text
}

// IndentedLine renders a two-space indented report and its trailing newline in one buffer.
func IndentedLine(report *Object, sizeHint int) string {
	var out strings.Builder
	out.Grow(sizeHint)
	writer := jsonWriter{out: &out, indent: "  "}
	writer.write(report, 0)
	out.WriteByte('\n')
	return out.String()
}

type jsonWriter struct {
	out    *strings.Builder
	indent string
}

func (w *jsonWriter) write(value Value, depth int) {
	switch typed := value.(type) {
	case nil, undefined:
		w.out.WriteString("null")
	case bool:
		w.out.WriteString(strconv.FormatBool(typed))
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			w.out.WriteString("null")
		} else {
			w.out.WriteString(jskit.NumberToString(typed))
		}
	case int:
		w.out.WriteString(strconv.Itoa(typed))
	case string:
		WriteQuoted(w.out, typed)
	case []any:
		w.writeArray(typed, depth)
	case []string:
		items := make([]any, len(typed))
		for index, item := range typed {
			items[index] = item
		}
		w.writeArray(items, depth)
	case []*Object:
		items := make([]any, len(typed))
		for index, item := range typed {
			items[index] = item
		}
		w.writeArray(items, depth)
	case *Object:
		if typed == nil {
			w.out.WriteString("null")
			return
		}
		w.writeObject(typed, depth)
	default:
		panic(fmt.Sprintf("jsv: cannot stringify %T", value))
	}
}

func (w *jsonWriter) newline(depth int) {
	if w.indent == "" {
		return
	}
	w.out.WriteByte('\n')
	for range depth {
		w.out.WriteString(w.indent)
	}
}

func (w *jsonWriter) writeArray(items []any, depth int) {
	if len(items) == 0 {
		w.out.WriteString("[]")
		return
	}
	w.out.WriteByte('[')
	for index, item := range items {
		if index > 0 {
			w.out.WriteByte(',')
		}
		w.newline(depth + 1)
		w.write(item, depth+1)
	}
	w.newline(depth)
	w.out.WriteByte(']')
}

func (w *jsonWriter) writeObject(object *Object, depth int) {
	written := 0
	for _, member := range object.members {
		if IsUndefined(member.Value) {
			continue
		}
		if written == 0 {
			w.out.WriteByte('{')
		} else {
			w.out.WriteByte(',')
		}
		written++
		w.newline(depth + 1)
		WriteQuoted(w.out, member.Key)
		w.out.WriteByte(':')
		if w.indent != "" {
			w.out.WriteByte(' ')
		}
		w.write(member.Value, depth+1)
	}
	if written == 0 {
		w.out.WriteString("{}")
		return
	}
	w.newline(depth)
	w.out.WriteByte('}')
}

// Quote is JSON.stringify(text).
func Quote(text string) string {
	var out strings.Builder
	out.Grow(len(text) + 2)
	WriteQuoted(&out, text)
	return out.String()
}

// WriteQuoted writes text quoted as JSON.stringify does: only the quote, the backslash and control characters are
// escaped (lowercase \u00xx); `<`, `&`, U+2028 and U+2029 stay raw.
func WriteQuoted(out *strings.Builder, text string) {
	const hexDigits = "0123456789abcdef"
	// A POSIX file name can hold any bytes. JavaScript strings cannot, and raw ones would make the JSON invalid.
	if !utf8.ValidString(text) {
		text = string([]rune(text))
	}
	out.WriteByte('"')
	start := 0
	for index := 0; index < len(text); index++ {
		character := text[index]
		if character >= 0x20 && character != '"' && character != '\\' {
			continue
		}
		out.WriteString(text[start:index])
		start = index + 1
		switch character {
		case '"':
			out.WriteString(`\"`)
		case '\\':
			out.WriteString(`\\`)
		case '\b':
			out.WriteString(`\b`)
		case '\f':
			out.WriteString(`\f`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			out.WriteString(`\u00`)
			out.WriteByte(hexDigits[character>>4])
			out.WriteByte(hexDigits[character&0xF])
		}
	}
	out.WriteString(text[start:])
	out.WriteByte('"')
}

// Parse is JSON.parse(text) with objects as *Object in source key order. A repeated key keeps its first position
// and last value, as JSON.parse does.
func Parse(text string) (Value, error) {
	parser := jsonParser{text: text}
	parser.skipSpace()
	value, err := parser.value()
	if err != nil {
		return nil, err
	}
	parser.skipSpace()
	if parser.at < len(parser.text) {
		return nil, parser.fail("unexpected data after the value")
	}
	return value, nil
}

type jsonParser struct {
	text  string
	at    int
	depth int
}

// maxDepth bounds the recursion: a file of millions of brackets overflows the stack, which ends the process.
const maxDepth = 100_000

// nested reads the object or array at the cursor one level deeper.
func (p *jsonParser) nested(read func() (Value, error)) (Value, error) {
	if p.depth >= maxDepth {
		return nil, jskit.ErrJSONTooDeep
	}
	p.depth++
	defer func() { p.depth-- }()
	return read()
}

func (p *jsonParser) fail(message string) error {
	return fmt.Errorf("jsv: %s at offset %d", message, p.at)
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

func (p *jsonParser) value() (Value, error) {
	if p.at >= len(p.text) {
		return nil, p.fail("unexpected end")
	}
	switch character := p.text[p.at]; {
	case character == '{':
		return p.nested(p.object)
	case character == '[':
		return p.nested(p.array)
	case character == '"':
		return p.string()
	case character == 't':
		return p.literal("true", true)
	case character == 'f':
		return p.literal("false", false)
	case character == 'n':
		return p.literal("null", nil)
	case character == '-' || (character >= '0' && character <= '9'):
		return p.number()
	}
	return nil, p.fail("unexpected character")
}

func (p *jsonParser) literal(word string, value Value) (Value, error) {
	if !strings.HasPrefix(p.text[p.at:], word) {
		return nil, p.fail("invalid literal")
	}
	p.at += len(word)
	return value, nil
}

func (p *jsonParser) take(character byte) bool {
	if p.at == len(p.text) || p.text[p.at] != character {
		return false
	}
	p.at++
	return true
}

func (p *jsonParser) digits() bool {
	start := p.at
	for p.at < len(p.text) && p.text[p.at] >= '0' && p.text[p.at] <= '9' {
		p.at++
	}
	return p.at > start
}

func (p *jsonParser) number() (Value, error) {
	start := p.at
	p.take('-')
	if !p.take('0') && !p.digits() {
		return nil, p.fail("invalid number")
	}
	if p.take('.') && !p.digits() {
		return nil, p.fail("invalid fraction")
	}
	if p.take('E') || p.take('e') {
		if !p.take('-') {
			p.take('+')
		}
		if !p.digits() {
			return nil, p.fail("invalid exponent")
		}
	}
	number, err := strconv.ParseFloat(p.text[start:p.at], 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return nil, p.fail("invalid number")
	}
	return number, nil
}

func (p *jsonParser) string() (string, error) {
	p.at++
	start := p.at
	for p.at < len(p.text) {
		character := p.text[p.at]
		if character == '"' {
			text := p.text[start:p.at]
			p.at++
			return text, nil
		}
		if character < 0x20 {
			return "", p.fail("unescaped control character")
		}
		if character == '\\' {
			break
		}
		p.at++
	}
	var out strings.Builder
	out.WriteString(p.text[start:p.at])
	for p.at < len(p.text) {
		character := p.text[p.at]
		switch {
		case character == '"':
			p.at++
			return out.String(), nil
		case character < 0x20:
			return "", p.fail("unescaped control character")
		case character == '\\':
			if p.at+1 >= len(p.text) {
				return "", p.fail("unterminated escape")
			}
			escape := p.text[p.at+1]
			p.at += 2
			switch escape {
			case '"', '\\', '/':
				out.WriteByte(escape)
			case 'b':
				out.WriteByte('\b')
			case 'f':
				out.WriteByte('\f')
			case 'n':
				out.WriteByte('\n')
			case 'r':
				out.WriteByte('\r')
			case 't':
				out.WriteByte('\t')
			case 'u':
				unit, ok := p.hex4()
				if !ok {
					return "", p.fail("invalid unicode escape")
				}
				if utf16.IsSurrogate(rune(unit)) && unit < 0xDC00 && strings.HasPrefix(p.text[p.at:], `\u`) {
					saved := p.at
					p.at += 2
					low, lowOK := p.hex4()
					if decoded := utf16.DecodeRune(rune(unit), rune(low)); lowOK && decoded != utf8.RuneError {
						out.WriteRune(decoded)
						continue
					}
					p.at = saved
				}
				out.WriteRune(rune(unit))
			default:
				return "", p.fail("invalid escape")
			}
		default:
			out.WriteByte(character)
			p.at++
		}
	}
	return "", p.fail("unterminated string")
}

func (p *jsonParser) hex4() (uint16, bool) {
	if p.at+4 > len(p.text) {
		return 0, false
	}
	value, err := strconv.ParseUint(p.text[p.at:p.at+4], 16, 16)
	if err != nil {
		return 0, false
	}
	p.at += 4
	return uint16(value), true
}

func (p *jsonParser) array() (Value, error) {
	p.at++
	items := []any{}
	p.skipSpace()
	if p.at < len(p.text) && p.text[p.at] == ']' {
		p.at++
		return items, nil
	}
	for {
		p.skipSpace()
		item, err := p.value()
		if err != nil {
			return nil, err
		}
		items = append(items, item)
		p.skipSpace()
		if p.at >= len(p.text) {
			return nil, p.fail("unterminated array")
		}
		if p.text[p.at] == ']' {
			p.at++
			return items, nil
		}
		if p.text[p.at] != ',' {
			return nil, p.fail("expected , or ]")
		}
		p.at++
	}
}

func (p *jsonParser) object() (Value, error) {
	p.at++
	object := &Object{}
	p.skipSpace()
	if p.at < len(p.text) && p.text[p.at] == '}' {
		p.at++
		return object, nil
	}
	for {
		p.skipSpace()
		if p.at >= len(p.text) || p.text[p.at] != '"' {
			return nil, p.fail("expected a key")
		}
		key, err := p.string()
		if err != nil {
			return nil, err
		}
		p.skipSpace()
		if p.at >= len(p.text) || p.text[p.at] != ':' {
			return nil, p.fail("expected :")
		}
		p.at++
		p.skipSpace()
		item, err := p.value()
		if err != nil {
			return nil, err
		}
		object.Set(key, item)
		p.skipSpace()
		if p.at >= len(p.text) {
			return nil, p.fail("unterminated object")
		}
		if p.text[p.at] == '}' {
			p.at++
			return object, nil
		}
		if p.text[p.at] != ',' {
			return nil, p.fail("expected , or }")
		}
		p.at++
	}
}

// Clone is a deep copy of objects and arrays, like structuredClone of plain JSON data.
func Clone(value Value) Value {
	switch typed := value.(type) {
	case *Object:
		if typed == nil {
			return typed
		}
		copied := &Object{members: make([]Member, len(typed.members))}
		for index, member := range typed.members {
			copied.members[index] = Member{Key: member.Key, Value: Clone(member.Value)}
		}
		for key, symbol := range typed.symbols {
			copied.SetSymbol(key, Clone(symbol))
		}
		copied.reindex()
		return copied
	case []any:
		copied := make([]any, len(typed))
		for index, item := range typed {
			copied[index] = Clone(item)
		}
		return copied
	}
	return value
}
