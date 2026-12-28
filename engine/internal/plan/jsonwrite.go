package plan

import (
	"strconv"
	"strings"
)

// jsonWriter writes JSON as JSON.stringify does: members in the order written, and only `"`, `\` and control
// characters escaped.
type jsonWriter struct {
	strings.Builder
	// open holds, per open object or array, whether it has a member yet.
	open     []bool
	afterKey bool
}

// separate writes the comma before a value, except for the value of a member whose key is written.
func (w *jsonWriter) separate() {
	if w.afterKey {
		w.afterKey = false
		return
	}
	if depth := len(w.open); depth > 0 {
		if w.open[depth-1] {
			w.WriteByte(',')
		}
		w.open[depth-1] = true
	}
}

func (w *jsonWriter) beginObject() {
	w.separate()
	w.WriteByte('{')
	w.open = append(w.open, false)
}

func (w *jsonWriter) beginArray() {
	w.separate()
	w.WriteByte('[')
	w.open = append(w.open, false)
}

func (w *jsonWriter) endObject() {
	w.open = w.open[:len(w.open)-1]
	w.WriteByte('}')
}

func (w *jsonWriter) endArray() {
	w.open = w.open[:len(w.open)-1]
	w.WriteByte(']')
}

func (w *jsonWriter) key(name string) {
	w.separate()
	writeJSONString(&w.Builder, name)
	w.WriteByte(':')
	w.afterKey = true
}

func (w *jsonWriter) str(text string) {
	w.separate()
	writeJSONString(&w.Builder, text)
}

func (w *jsonWriter) boolean(value bool) {
	w.separate()
	w.WriteString(strconv.FormatBool(value))
}

func (w *jsonWriter) integer(value int) {
	w.separate()
	w.WriteString(strconv.Itoa(value))
}

// raw writes a value already encoded as JSON.
func (w *jsonWriter) raw(text string) {
	w.separate()
	w.WriteString(text)
}

func (w *jsonWriter) strings(values []string) {
	w.beginArray()
	for _, value := range values {
		w.str(value)
	}
	w.endArray()
}

// pairs writes [[first, second], ...].
func (w *jsonWriter) pairs(values [][2]string) {
	w.beginArray()
	for _, pair := range values {
		w.beginArray()
		w.str(pair[0])
		w.str(pair[1])
		w.endArray()
	}
	w.endArray()
}

func writeJSONString(builder *strings.Builder, text string) {
	const hex = "0123456789abcdef"
	builder.WriteByte('"')
	start := 0
	for index := 0; index < len(text); index++ {
		char := text[index]
		if char >= 0x20 && char != '"' && char != '\\' {
			continue
		}
		builder.WriteString(text[start:index])
		switch char {
		case '"':
			builder.WriteString(`\"`)
		case '\\':
			builder.WriteString(`\\`)
		case '\b':
			builder.WriteString(`\b`)
		case '\f':
			builder.WriteString(`\f`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			builder.WriteString(`\u00`)
			builder.WriteByte(hex[char>>4])
			builder.WriteByte(hex[char&0xf])
		}
		start = index + 1
	}
	builder.WriteString(text[start:])
	builder.WriteByte('"')
}
