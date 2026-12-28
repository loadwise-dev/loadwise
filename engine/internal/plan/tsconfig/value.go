package tsconfig

import (
	"cmp"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// undefinedValue is JavaScript's undefined: a property that holds it still keeps its place among the keys, but
// JSON.stringify leaves it out.
type undefinedValue struct{}

// Undefined is the value of an option a config named without a usable value.
var Undefined any = undefinedValue{}

// Object is a JavaScript object with its property order: integer-like keys first in ascending order, then the
// other keys in insertion order. Assigning an existing key keeps its position. Values are nil (null), bool,
// float64, string, []any, *Object or Undefined.
type Object struct {
	keys   []string
	values map[string]any
}

// NewObject returns an empty object.
func NewObject() *Object {
	return &Object{values: map[string]any{}}
}

// Get returns the value of key and whether the object has that property.
func (object *Object) Get(key string) (any, bool) {
	if object == nil {
		return nil, false
	}
	value, ok := object.values[key]
	return value, ok
}

// Defined reports whether key holds a value other than undefined, like `options[key] !== undefined`.
func (object *Object) Defined(key string) bool {
	value, ok := object.Get(key)
	return ok && value != Undefined
}

// Set assigns key, appending it when the object does not have it yet.
func (object *Object) Set(key string, value any) {
	if _, ok := object.values[key]; !ok {
		object.insertKey(key)
	}
	object.values[key] = value
}

func (object *Object) insertKey(key string) {
	index, isIndex := arrayIndex(key)
	if !isIndex {
		object.keys = append(object.keys, key)
		return
	}
	position := 0
	for position < len(object.keys) {
		other, otherIsIndex := arrayIndex(object.keys[position])
		if !otherIsIndex || other > index {
			break
		}
		position++
	}
	object.keys = append(object.keys, "")
	copy(object.keys[position+1:], object.keys[position:])
	object.keys[position] = key
}

// Delete removes key.
func (object *Object) Delete(key string) {
	if _, ok := object.values[key]; !ok {
		return
	}
	delete(object.values, key)
	for index, existing := range object.keys {
		if existing == key {
			object.keys = append(object.keys[:index:index], object.keys[index+1:]...)
			return
		}
	}
}

// Keys returns the property names in JavaScript enumeration order.
func (object *Object) Keys() []string {
	if object == nil {
		return nil
	}
	return append([]string(nil), object.keys...)
}

// Len returns the number of properties, including undefined ones.
func (object *Object) Len() int {
	if object == nil {
		return 0
	}
	return len(object.keys)
}

// Clone returns a shallow copy, like `{ ...object }`.
func (object *Object) Clone() *Object {
	clone := &Object{keys: append([]string(nil), object.keys...), values: make(map[string]any, len(object.values))}
	for key, value := range object.values {
		clone.values[key] = value
	}
	return clone
}

// assign copies every property of source onto object, like TypeScript's `assign`.
func (object *Object) assign(source *Object) *Object {
	if source == nil {
		return object
	}
	for _, key := range source.keys {
		object.Set(key, source.values[key])
	}
	return object
}

// MarshalJSON writes the object as JSON.stringify does.
func (object *Object) MarshalJSON() ([]byte, error) {
	var builder strings.Builder
	writeJSON(&builder, object)
	return []byte(builder.String()), nil
}

// Stringify returns JSON.stringify(value).
func Stringify(value any) string {
	var builder strings.Builder
	writeJSON(&builder, value)
	return builder.String()
}

func arrayIndex(key string) (uint64, bool) {
	if key == "" || len(key) > 10 || (len(key) > 1 && key[0] == '0') {
		return 0, false
	}
	index, err := strconv.ParseUint(key, 10, 64)
	if err != nil || index >= math.MaxUint32 {
		return 0, false
	}
	return index, true
}

func writeJSON(builder *strings.Builder, value any) {
	switch typed := value.(type) {
	case nil:
		builder.WriteString("null")
	case bool:
		builder.WriteString(strconv.FormatBool(typed))
	case float64:
		builder.WriteString(jsNumber(typed))
	case string:
		writeJSONString(builder, typed)
	case []any:
		builder.WriteByte('[')
		for index, element := range typed {
			if index > 0 {
				builder.WriteByte(',')
			}
			if element == Undefined {
				builder.WriteString("null")
			} else {
				writeJSON(builder, element)
			}
		}
		builder.WriteByte(']')
	case []string:
		builder.WriteByte('[')
		for index, element := range typed {
			if index > 0 {
				builder.WriteByte(',')
			}
			writeJSONString(builder, element)
		}
		builder.WriteByte(']')
	case *Object:
		builder.WriteByte('{')
		first := true
		for _, key := range typed.keys {
			element := typed.values[key]
			if element == Undefined {
				continue
			}
			if !first {
				builder.WriteByte(',')
			}
			first = false
			writeJSONString(builder, key)
			builder.WriteByte(':')
			writeJSON(builder, element)
		}
		builder.WriteByte('}')
	default:
		builder.WriteString("null")
	}
}

func writeJSONString(builder *strings.Builder, text string) {
	const hex = "0123456789abcdef"
	builder.WriteByte('"')
	for _, char := range text {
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
			if char < 0x20 || (char >= 0xd800 && char <= 0xdfff) {
				builder.WriteString(`\u00`)
				builder.WriteByte(hex[char>>4&0xf])
				builder.WriteByte(hex[char&0xf])
			} else {
				builder.WriteRune(char)
			}
		}
	}
	builder.WriteByte('"')
}

// jsNumber formats a number as JavaScript's Number.prototype.toString does.
func jsNumber(number float64) string {
	switch {
	case math.IsNaN(number), math.IsInf(number, 0):
		return "null"
	case number == 0:
		return "0"
	}
	sign := ""
	if number < 0 {
		sign = "-"
		number = -number
	}
	formatted := strconv.FormatFloat(number, 'e', -1, 64)
	mantissa, exponentText, _ := strings.Cut(formatted, "e")
	digits := strings.Replace(mantissa, ".", "", 1)
	exponent, _ := strconv.Atoi(exponentText)
	point := exponent + 1
	count := len(digits)
	switch {
	case count <= point && point <= 21:
		return sign + digits + strings.Repeat("0", point-count)
	case 0 < point && point <= 21:
		return sign + digits[:point] + "." + digits[point:]
	case -6 < point && point <= 0:
		return sign + "0." + strings.Repeat("0", -point) + digits
	}
	exponentSign := "+"
	if point-1 < 0 {
		exponentSign = "-"
	}
	result := digits[:1]
	if count > 1 {
		result += "." + digits[1:]
	}
	return sign + result + "e" + exponentSign + strconv.Itoa(absInt(point-1))
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

// compareUTF16 orders strings by UTF-16 code units, as JavaScript's `<` does.
func compareUTF16(left, right string) int {
	for left != "" && right != "" {
		leftRune, leftSize := utf8.DecodeRuneInString(left)
		rightRune, rightSize := utf8.DecodeRuneInString(right)
		if leftRune != rightRune {
			leftHigh, leftLow := utf16.EncodeRune(leftRune)
			rightHigh, rightLow := utf16.EncodeRune(rightRune)
			if leftHigh == utf8.RuneError {
				leftHigh = leftRune
			}
			if rightHigh == utf8.RuneError {
				rightHigh = rightRune
			}
			if leftHigh != rightHigh {
				return cmp.Compare(leftHigh, rightHigh)
			}
			return cmp.Compare(leftLow, rightLow)
		}
		left, right = left[leftSize:], right[rightSize:]
	}
	return cmp.Compare(len(left), len(right))
}

// jsTruthy reports JavaScript truthiness.
func jsTruthy(value any) bool {
	switch typed := value.(type) {
	case nil, undefinedValue:
		return false
	case bool:
		return typed
	case float64:
		return typed != 0 && !math.IsNaN(typed)
	case string:
		return typed != ""
	}
	return true
}

// jsTypeOf returns JavaScript's typeof.
func jsTypeOf(value any) string {
	switch value.(type) {
	case undefinedValue:
		return "undefined"
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	}
	return "object"
}
