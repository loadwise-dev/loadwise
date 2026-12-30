package jskit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

// JSONStringify is JSON.stringify(value) for nil, bool, string, the integer and float types, []any, []string and any
// json.Marshaler whose output has its keys in JavaScript order (rule.Object). A map[string]any panics: its order is
// undefined. Like JavaScript, NaN and Infinity become null and -0 becomes 0.
func JSONStringify(value any) string {
	return JSONStringifyIndent(value, 0)
}

// JSONStringifyIndent is JSON.stringify(value, null, indent); indent is clamped to 0..10 spaces.
func JSONStringifyIndent(value any, indent int) string {
	var buffer strings.Builder
	writer := jsonWriter{out: &buffer, indent: strings.Repeat(" ", min(max(indent, 0), 10))}
	writer.write(value, 0)
	return buffer.String()
}

type jsonWriter struct {
	out    *strings.Builder
	indent string
}

func (w *jsonWriter) write(value any, depth int) {
	switch typed := value.(type) {
	case nil:
		w.out.WriteString("null")
	case bool:
		w.out.WriteString(strconv.FormatBool(typed))
	case string:
		writeJSONString(w.out, typed)
	case float64:
		w.writeNumber(typed)
	case float32:
		w.writeNumber(float64(typed))
	case int:
		w.out.WriteString(strconv.FormatInt(int64(typed), 10))
	case int8:
		w.out.WriteString(strconv.FormatInt(int64(typed), 10))
	case int16:
		w.out.WriteString(strconv.FormatInt(int64(typed), 10))
	case int32:
		w.out.WriteString(strconv.FormatInt(int64(typed), 10))
	case int64:
		w.out.WriteString(strconv.FormatInt(typed, 10))
	case uint:
		w.out.WriteString(strconv.FormatUint(uint64(typed), 10))
	case uint8:
		w.out.WriteString(strconv.FormatUint(uint64(typed), 10))
	case uint16:
		w.out.WriteString(strconv.FormatUint(uint64(typed), 10))
	case uint32:
		w.out.WriteString(strconv.FormatUint(uint64(typed), 10))
	case uint64:
		w.out.WriteString(strconv.FormatUint(typed, 10))
	case json.Number:
		parsed, err := strconv.ParseFloat(string(typed), 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			panic("jskit: invalid json.Number " + string(typed))
		}
		w.writeNumber(parsed)
	case []string:
		items := make([]any, len(typed))
		for index, item := range typed {
			items[index] = item
		}
		w.write(items, depth)
	case []any:
		w.writeArray(typed, depth)
	case json.Marshaler:
		w.writeMarshaled(typed, depth)
	default:
		panic(fmt.Sprintf("jskit: JSONStringify does not support %T", value))
	}
}

func (w *jsonWriter) writeNumber(number float64) {
	if math.IsNaN(number) || math.IsInf(number, 0) {
		w.out.WriteString("null")
		return
	}
	w.out.WriteString(NumberToString(number))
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

// writeJSONString quotes text as JSON.stringify does: only the quote, the backslash and control characters are
// escaped (lowercase \u00xx); `<`, `&`, U+2028 and U+2029 stay raw. Invalid UTF-8 becomes U+FFFD.
func writeJSONString(out *strings.Builder, text string) {
	const hexDigits = "0123456789abcdef"
	out.WriteByte('"')
	for _, character := range text {
		switch {
		case character == '"':
			out.WriteString(`\"`)
		case character == '\\':
			out.WriteString(`\\`)
		case character == '\b':
			out.WriteString(`\b`)
		case character == '\f':
			out.WriteString(`\f`)
		case character == '\n':
			out.WriteString(`\n`)
		case character == '\r':
			out.WriteString(`\r`)
		case character == '\t':
			out.WriteString(`\t`)
		case character < 0x20:
			out.WriteString(`\u00`)
			out.WriteByte(hexDigits[character>>4])
			out.WriteByte(hexDigits[character&0xF])
		default:
			out.WriteRune(character)
		}
	}
	out.WriteByte('"')
}

// Stream the tokens in their original order, applying JavaScript escaping, numbers and indentation.
func (w *jsonWriter) writeMarshaled(marshaler json.Marshaler, depth int) {
	encoded, err := marshaler.MarshalJSON()
	if err != nil {
		panic("jskit: MarshalJSON failed: " + err.Error())
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	w.writeToken(decoder, depth)
	if _, err := decoder.Token(); err != io.EOF {
		panic("jskit: trailing data after MarshalJSON output")
	}
}

func nextJSONToken(decoder *json.Decoder) json.Token {
	token, err := decoder.Token()
	if err != nil {
		panic("jskit: invalid MarshalJSON output: " + err.Error())
	}
	return token
}

func (w *jsonWriter) writeToken(decoder *json.Decoder, depth int) {
	token := nextJSONToken(decoder)
	delimiter, isDelimiter := token.(json.Delim)
	if !isDelimiter {
		w.write(token, depth)
		return
	}
	w.out.WriteByte(byte(delimiter))
	first := true
	for decoder.More() {
		if !first {
			w.out.WriteByte(',')
		}
		first = false
		w.newline(depth + 1)
		if delimiter == '{' {
			key, ok := nextJSONToken(decoder).(string)
			if !ok {
				panic("jskit: invalid MarshalJSON output: expected object key")
			}
			writeJSONString(w.out, key)
			w.out.WriteByte(':')
			if w.indent != "" {
				w.out.WriteByte(' ')
			}
		}
		w.writeToken(decoder, depth+1)
	}
	if !first {
		w.newline(depth)
	}
	// Token verifies that the closing delimiter matches the opening one.
	closing, ok := nextJSONToken(decoder).(json.Delim)
	if !ok {
		panic("jskit: invalid MarshalJSON output: expected closing delimiter")
	}
	w.out.WriteByte(byte(closing))
}
