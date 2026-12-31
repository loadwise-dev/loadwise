package jskit

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"
)

// maxArrayIndex is the largest property name JavaScript treats as an array index: 2^32 - 2.
const maxArrayIndex = 1<<32 - 2

// arrayIndex reports the value of a property name that is an array index in its canonical spelling ("0", "17"; not
// "01" or "-1"). JavaScript lists such keys of an object first, in ascending order.
func arrayIndex(key string) (uint64, bool) {
	if key == "" || (len(key) > 1 && key[0] == '0') {
		return 0, false
	}
	index, err := strconv.ParseUint(key, 10, 64)
	return index, err == nil && index <= maxArrayIndex
}

// JSONParse is JSON.parse(text): nil, bool, float64, string, []any and, for an object, *Map[string, any] with its
// keys in the order Object.keys lists them (array-index keys ascending, then the others as written; a repeated key
// keeps its first place and its last value). An error stands for the SyntaxError.
// Known gaps: a number too large for a float64 is an error here and Infinity in JavaScript, and so is a value nested
// deeper than maxJSONDepth.
func JSONParse(text string) (any, error) {
	return parseJSON(strings.NewReader(text))
}

// JSONParseBytes is JSONParse without copying a complete byte buffer into a string.
func JSONParseBytes(content []byte) (any, error) {
	return parseJSON(bytes.NewReader(content))
}

func parseJSON(input io.Reader) (any, error) {
	decoder := json.NewDecoder(input)
	value, err := parseJSONValue(decoder, 0)
	if err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected text after the JSON value")
	}
	return value, nil
}

// maxJSONDepth stays within the limit of encoding/json, whose own error does not tell a deep text from an invalid one.
// Without a limit a file of millions of brackets overflows the stack, which ends the process.
const maxJSONDepth = 10_000

// ErrJSONTooDeep is JSONParse's error for a value nested past maxJSONDepth, which JavaScript would read. A caller that
// names the file says so instead of calling the JSON invalid.
var ErrJSONTooDeep = errors.New("is nested too deeply to read")

func parseJSONValue(decoder *json.Decoder, depth int) (any, error) {
	if depth >= maxJSONDepth {
		return nil, ErrJSONTooDeep
	}
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('['):
		items := []any{}
		for decoder.More() {
			item, err := parseJSONValue(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		_, err := decoder.Token()
		return items, err
	case json.Delim('{'):
		written := NewMap[string, any]()
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			value, err := parseJSONValue(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			written.Set(key.(string), value)
		}
		_, err := decoder.Token()
		return inKeyOrder(written), err
	}
	return token, nil
}

// inKeyOrder moves the array-index keys of an object to the front, in ascending order.
func inKeyOrder(written *Map[string, any]) *Map[string, any] {
	keys := written.Keys()
	var indexKeys, otherKeys []string
	for _, key := range keys {
		if _, isIndex := arrayIndex(key); isIndex {
			indexKeys = append(indexKeys, key)
		} else {
			otherKeys = append(otherKeys, key)
		}
	}
	if len(indexKeys) == 0 {
		return written
	}
	sort.Slice(indexKeys, func(left, right int) bool {
		leftIndex, _ := arrayIndex(indexKeys[left])
		rightIndex, _ := arrayIndex(indexKeys[right])
		return leftIndex < rightIndex
	})
	ordered := NewMap[string, any]()
	for _, key := range append(indexKeys, otherKeys...) {
		value, _ := written.Get(key)
		ordered.Set(key, value)
	}
	return ordered
}
