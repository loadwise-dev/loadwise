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

// orderedObject is a decoded Marshaler object: keys in the order the Marshaler wrote them.
type orderedObject struct {
	keys   []string
	values []any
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
	case int8, int16, int32, int64:
		w.out.WriteString(fmt.Sprint(typed))
	case uint, uint8, uint16, uint32, uint64:
		w.out.WriteString(fmt.Sprint(typed))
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
	case *orderedObject:
		w.writeObject(typed, depth)
	case json.Marshaler:
		w.write(decodeMarshaled(typed), depth)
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

func (w *jsonWriter) writeObject(object *orderedObject, depth int) {
	if len(object.keys) == 0 {
		w.out.WriteString("{}")
		return
	}
	w.out.WriteByte('{')
	for index, key := range object.keys {
		if index > 0 {
			w.out.WriteByte(',')
		}
		w.newline(depth + 1)
		writeJSONString(w.out, key)
		w.out.WriteByte(':')
		if w.indent != "" {
			w.out.WriteByte(' ')
		}
		w.write(object.values[index], depth+1)
	}
	w.newline(depth)
	w.out.WriteByte('}')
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

// decodeMarshaled turns a Marshaler's output into a tree that keeps key order, so it can be re-escaped and re-indented
// the way JavaScript would.
func decodeMarshaled(marshaler json.Marshaler) any {
	encoded, err := marshaler.MarshalJSON()
	if err != nil {
		panic("jskit: MarshalJSON failed: " + err.Error())
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	tree := decodeToken(decoder)
	if _, err := decoder.Token(); err != io.EOF {
		panic("jskit: trailing data after MarshalJSON output")
	}
	return tree
}

func decodeToken(decoder *json.Decoder) any {
	token, err := decoder.Token()
	if err != nil {
		panic("jskit: invalid MarshalJSON output: " + err.Error())
	}
	delimiter, isDelimiter := token.(json.Delim)
	if !isDelimiter {
		return token
	}
	if delimiter == '[' {
		items := []any{}
		for decoder.More() {
			items = append(items, decodeToken(decoder))
		}
		_, _ = decoder.Token()
		return items
	}
	object := &orderedObject{}
	for decoder.More() {
		key, _ := decoder.Token()
		object.keys = append(object.keys, key.(string))
		object.values = append(object.values, decodeToken(decoder))
	}
	_, _ = decoder.Token()
	return object
}
