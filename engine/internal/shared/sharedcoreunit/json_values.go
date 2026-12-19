package sharedcoreunit

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/template"
)

// The decoded config is what `JSON.parse` returns: *rule.Object (keys in source order), []any, string, float64, bool
// and nil. system.IsRecord does not accept *rule.Object, which the validators of the other units take, so the record
// test lives here.

// parseOrderedJSON is `JSON.parse` with the key order of the text kept. A syntax error is a
// *template.JSONSyntaxError, the SyntaxError the TS catches.
func parseOrderedJSON(text string) (any, error) {
	var checked any
	validator := json.NewDecoder(strings.NewReader(text))
	if err := validator.Decode(&checked); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, &template.JSONSyntaxError{Message: "Unexpected end of JSON input"}
		}
		return nil, &template.JSONSyntaxError{Message: err.Error()}
	}
	// JSON.parse rejects anything after the value, but allows whitespace. Decoder.More stops at a stray `]` or `}`, so
	// the next token must be the end of the text.
	if _, trailingErr := validator.Token(); !errors.Is(trailingErr, io.EOF) {
		return nil, &template.JSONSyntaxError{Message: "Unexpected non-whitespace character after JSON"}
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	return decodeOrderedValue(decoder), nil
}

func decodeOrderedValue(decoder *json.Decoder) any {
	token, _ := decoder.Token()
	switch value := token.(type) {
	case json.Delim:
		if value == '[' {
			items := []any{}
			for decoder.More() {
				items = append(items, decodeOrderedValue(decoder))
			}
			_, _ = decoder.Token()
			return items
		}
		object := rule.NewObject()
		for decoder.More() {
			key, _ := decoder.Token()
			object.Set(key.(string), decodeOrderedValue(decoder))
		}
		_, _ = decoder.Token()
		return object
	case json.Number:
		// An out-of-range literal is Infinity in JavaScript, which ParseFloat also returns.
		number, _ := strconv.ParseFloat(string(value), 64)
		return number
	}
	return token
}

// isRecord is isRecord of system/is-record.ts for a decoded value.
func isRecord(value any) bool {
	object, isObject := value.(*rule.Object)
	return isObject && object != nil
}

func asRecord(value any) *rule.Object {
	object, _ := value.(*rule.Object)
	return object
}

// isArrayIndex is whether a key is a canonical array index, which JavaScript lists before the other keys.
func isArrayIndex(key string) bool {
	if key == "" || len(key) > 10 || (len(key) > 1 && key[0] == '0') {
		return false
	}
	number, err := strconv.ParseUint(key, 10, 64)
	return err == nil && number < math.MaxUint32
}

// ownKeys is Object.keys: array indices ascending, then the other keys in insertion order.
func ownKeys(object *rule.Object) []string {
	keys := object.Keys()
	indices := []string{}
	others := make([]string, 0, len(keys))
	for _, key := range keys {
		if isArrayIndex(key) {
			indices = append(indices, key)
		} else {
			others = append(others, key)
		}
	}
	if len(indices) == 0 {
		return others
	}
	sort.SliceStable(indices, func(left int, right int) bool {
		leftNumber, _ := strconv.ParseUint(indices[left], 10, 64)
		rightNumber, _ := strconv.ParseUint(indices[right], 10, 64)
		return leftNumber < rightNumber
	})
	return append(indices, others...)
}

// hasOwn is Object.hasOwn(object, key): a key whose value is null counts.
func hasOwn(object *rule.Object, key string) bool {
	_, exists := object.Get(key)
	return exists
}

// property is `object[key]`: nil stands for both undefined and null, which the callers do not tell apart.
func property(object *rule.Object, key string) any {
	value, _ := object.Get(key)
	return value
}

func isNumberInteger(value any) bool {
	number, isNumber := value.(float64)
	return isNumber && !math.IsInf(number, 0) && !math.IsNaN(number) && number == math.Trunc(number)
}

// templateString is the string a template literal makes of a decoded value.
func templateString(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case string:
		return typed
	case bool:
		return strconv.FormatBool(typed)
	case float64:
		return jskit.NumberToString(typed)
	case []any:
		parts := make([]string, len(typed))
		for index, item := range typed {
			if item != nil {
				parts[index] = templateString(item)
			}
		}
		return strings.Join(parts, ",")
	}
	return "[object Object]"
}

func containsString(list []string, text string) bool {
	for _, entry := range list {
		if entry == text {
			return true
		}
	}
	return false
}

func itoa(number int) string {
	return strconv.Itoa(number)
}

// utf8Continuation is the range of a continuation byte.
const (
	utf8ContinuationLow  = 0x80
	utf8ContinuationHigh = 0xBF
)

// decodeUTF8Lossy is `buffer.toString('utf8')`: the WHATWG decoder replaces each maximal invalid subpart by one U+FFFD,
// where strings.ToValidUTF8 replaces a whole run by one.
func decodeUTF8Lossy(contents string) string {
	if utf8.ValidString(contents) {
		return contents
	}
	var decoded strings.Builder
	for index := 0; index < len(contents); {
		character, width := utf8.DecodeRuneInString(contents[index:])
		if character != utf8.RuneError || width > 1 {
			decoded.WriteString(contents[index : index+width])
			index += width
			continue
		}
		index += invalidUTF8Length(contents[index:])
		decoded.WriteRune(utf8.RuneError)
	}
	return decoded.String()
}

// invalidUTF8Length is the length of the maximal subpart of a valid sequence at the start of an invalid one.
func invalidUTF8Length(rest string) int {
	lead := rest[0]
	needed, low, high := 0, byte(utf8ContinuationLow), byte(utf8ContinuationHigh)
	switch {
	case lead >= 0xC2 && lead <= 0xDF:
		needed = 1
	case lead >= 0xE0 && lead <= 0xEF:
		needed = 2
		if lead == 0xE0 {
			low = 0xA0
		}
		if lead == 0xED {
			high = 0x9F
		}
	case lead >= 0xF0 && lead <= 0xF4:
		needed = 3
		if lead == 0xF0 {
			low = 0x90
		}
		if lead == 0xF4 {
			high = 0x8F
		}
	}
	length := 1
	for ; length <= needed && length < len(rest); length++ {
		if rest[length] < low || rest[length] > high {
			break
		}
		low, high = utf8ContinuationLow, utf8ContinuationHigh
	}
	return length
}
