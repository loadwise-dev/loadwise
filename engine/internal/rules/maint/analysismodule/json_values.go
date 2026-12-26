package analysismodule

import (
	"sort"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// jsonObject is a decoded JSON object (`Record<string, unknown>`) with its key order. The values are the ones
// tsoptions.ParseConfigFileTextToJson produces: *collections.OrderedMap, []any, string, float64, bool and nil.
type jsonObject = *collections.OrderedMap[string, any]

// asJSONObject is `isRecord(value)` for a decoded value.
func asJSONObject(value any) (jsonObject, bool) {
	object, ok := value.(jsonObject)
	return object, ok && object != nil
}

// isArrayIndexKey: a canonical array index key such as "0" or "12", which JavaScript lists before every other key.
func isArrayIndexKey(key string) bool {
	if key == "" || (len(key) > 1 && key[0] == '0') {
		return false
	}
	number, err := strconv.ParseUint(key, 10, 32)
	return err == nil && number < 4294967295
}

// objectKeys is `Object.keys(object)`: array indices ascending, then the other keys in insertion order.
func objectKeys(object jsonObject) []string {
	indices := []string{}
	others := []string{}
	for key := range object.Keys() {
		if isArrayIndexKey(key) {
			indices = append(indices, key)
		} else {
			others = append(others, key)
		}
	}
	sort.SliceStable(indices, func(left, right int) bool {
		leftNumber, _ := strconv.ParseUint(indices[left], 10, 32)
		rightNumber, _ := strconv.ParseUint(indices[right], 10, 32)
		return leftNumber < rightNumber
	})
	return append(indices, others...)
}

// objectValues is `Object.values(object)`.
func objectValues(object jsonObject) []any {
	values := []any{}
	for _, key := range objectKeys(object) {
		value, _ := object.Get(key)
		values = append(values, value)
	}
	return values
}

// stringValues: every string in a decoded value, depth first.
func stringValues(value any) []string {
	switch typed := value.(type) {
	case string:
		return []string{typed}
	case []any:
		values := []string{}
		for _, item := range typed {
			values = append(values, stringValues(item)...)
		}
		return values
	case jsonObject:
		values := []string{}
		if typed == nil {
			return values
		}
		for _, item := range objectValues(typed) {
			values = append(values, stringValues(item)...)
		}
		return values
	}
	return []string{}
}

// readConfig is `ts.parseConfigFileTextToJson(file, text).config ?? {}` of the file below root: an empty object when
// the file is missing or does not hold an object.
func readConfig(fileSystem vfs.FS, root string, file string) jsonObject {
	return (*configCache)(nil).read(fileSystem, root, file)
}

// configCache keeps the parsed configuration of one scan, because many checks read every package.json. Its objects are
// shared and must not be changed. A nil cache parses each time.
type configCache struct{ parsed rule.Memo[string, jsonObject] }

// read is readConfig. It asks the file system each time, which records what each part of the scan depends on.
func (cache *configCache) read(fileSystem vfs.FS, root string, file string) jsonObject {
	absolute := platformJoin(root, file)
	text, ok := fileSystem.ReadFile(absolute)
	if !ok {
		return &collections.OrderedMap[string, any]{}
	}
	parse := func() jsonObject { return parseConfigObject(absolute, text) }
	if cache == nil {
		return parse()
	}
	return cache.parsed.Get(absolute, parse)
}

func (project scannedProject) readConfig(file string) jsonObject {
	return project.configs.read(project.fileSystem, project.root, file)
}

// parseConfigObject parses JSON with comments and trailing commas as the compiler's config reader does.
func parseConfigObject(absolute string, text string) jsonObject {
	config, _ := tsoptions.ParseConfigFileTextToJson(absolute, tspath.Path(absolute), text)
	if object, ok := asJSONObject(config); ok {
		return object
	}
	return &collections.OrderedMap[string, any]{}
}
