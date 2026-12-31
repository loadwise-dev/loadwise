package agentinit

// The JSON settings files, read and written back as JSON.parse and JSON.stringify would.

import (
	"cmp"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

const byteOrderMark = "\ufeff"

// arrayIndex is the number a key stands for when JavaScript lists it before the other keys.
func arrayIndex(key string) (uint64, bool) {
	index, err := strconv.ParseUint(key, 10, 32)
	return index, err == nil && index < 1<<32-1 && strconv.FormatUint(index, 10) == key
}

// inKeyOrder lists integer keys first and ascending in every object, as a JavaScript object does.
func inKeyOrder(value jsv.Value) jsv.Value {
	switch typed := value.(type) {
	case []any:
		for index, item := range typed {
			typed[index] = inKeyOrder(item)
		}
	case *jsv.Object:
		members := slices.Clone(typed.Members())
		slices.SortStableFunc(members, func(left, right jsv.Member) int {
			leftIndex, leftIs := arrayIndex(left.Key)
			rightIndex, rightIs := arrayIndex(right.Key)
			switch {
			case leftIs && rightIs:
				return cmp.Compare(leftIndex, rightIndex)
			case leftIs:
				return -1
			case rightIs:
				return 1
			}
			return 0
		})
		for index := range members {
			members[index].Value = inKeyOrder(members[index].Value)
		}
		return jsv.NewObject(members...)
	}
	return value
}

var surrogateEscape = jsre.MustCompile(`\\u[dD][89a-fA-F][0-9a-fA-F]{2}`, "")

// holdsLoneSurrogate: half of a surrogate pair cannot be held in a Go string, so such a file would not be written back
// as it was read.
func holdsLoneSurrogate(text string, value jsv.Value) bool {
	return surrogateEscape.Test(text) && strings.ContainsRune(jsv.MustStringify(value, 0), '\uFFFD') &&
		!strings.ContainsRune(text, '\uFFFD') && !strings.Contains(strings.ToLower(text), `\ufffd`)
}

// parseJSON is JSON.parse of the text without its byte order mark.
func parseJSON(text string) (jsv.Value, error) {
	text = strings.TrimPrefix(text, byteOrderMark)
	// The reader of jsv also accepts some text JSON.parse refuses, such as raw control characters in a string.
	if !json.Valid([]byte(text)) {
		return nil, errors.New("not JSON")
	}
	value, err := jsv.Parse(text)
	if err != nil {
		return nil, err
	}
	value = inKeyOrder(value)
	if holdsLoneSurrogate(text, value) {
		return nil, errors.New("not JSON")
	}
	return value, nil
}

var indentedKey = jsre.MustCompile(`^([ \t]+)"`, "m")

func detectIndent(text string) string {
	if match := indentedKey.Exec(text); match != nil {
		indent, _ := match.Group(1)
		return indent
	}
	return "  "
}

// stringifyIndented is JSON.stringify(value, null, indent) with a text as the indent.
func stringifyIndented(value jsv.Value, indent string) string {
	// JSON.stringify uses the first ten characters only.
	indent = indent[:min(len(indent), 10)]
	// Strings hold no raw line feed, so with one space each line's leading spaces count its depth.
	lines := strings.Split(jsv.MustStringify(value, 1), "\n")
	for index, line := range lines {
		rest := strings.TrimLeft(line, " ")
		lines[index] = strings.Repeat(indent, len(line)-len(rest)) + rest
	}
	return strings.Join(lines, "\n")
}

// serializeJSON keeps an existing file's indentation and line endings.
func serializeJSON(value *jsv.Object, original string, exists bool) string {
	if !exists {
		return jsv.MustStringify(value, 2) + "\n"
	}
	serialized := stringifyIndented(value, detectIndent(original)) + "\n"
	if strings.Contains(original, "\r\n") {
		return strings.ReplaceAll(serialized, "\n", "\r\n")
	}
	return serialized
}
