// Port of lib/shared/system/read-json.ts.
package system

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// byteOrderMark is dropped before parsing: editors on Windows may save a file with one, which `JSON.parse` rejects.
const byteOrderMark = "\uFEFF"

// ParseJsonFile reads and parses a UTF-8 JSON file into the decoded value (`map[string]any`, `[]any`, `string`,
// `float64`, `bool`, nil). The result is unchecked, like `JSON.parse`; an error stands for what `fs.readFileSync` or
// `JSON.parse` throws. Object key order is not kept: use ParseJsonFileOrdered where it can reach output.
func ParseJsonFile(fileSystem vfs.FS, filename string) (any, error) {
	parsed, err := ParseJsonFileOrdered(fileSystem, filename)
	if err != nil {
		return nil, err
	}
	return plainJSONValue(parsed), nil
}

// ParseJsonFileOrdered is ParseJsonFile with each object as a `*jskit.Map[string, any]` that lists its keys in the
// order `Object.keys` does.
func ParseJsonFileOrdered(fileSystem vfs.FS, filename string) (any, error) {
	bytes, ok := rule.ReadFileBytes(fileSystem, filename)
	if !ok {
		return nil, newNodeError("ENOENT", "open", filename)
	}
	return jskit.JSONParse(strings.TrimPrefix(decodeUTF8Lossy(bytes), byteOrderMark))
}

// plainJSONValue turns the ordered objects of jskit.JSONParse into `map[string]any`.
func plainJSONValue(value any) any {
	switch typed := value.(type) {
	case *jskit.Map[string, any]:
		plain := make(map[string]any, typed.Len())
		typed.Each(func(key string, member any) { plain[key] = plainJSONValue(member) })
		return plain
	case []any:
		for index, member := range typed {
			typed[index] = plainJSONValue(member)
		}
	}
	return value
}
