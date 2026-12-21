package contracts

import (
	"math"
	"sort"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// record is a parsed JSON object, keys in JavaScript order.
type record = *jskit.Map[string, any]

// jsonNull is JSON null inside a parsed document. Go's nil stands for undefined (a missing member), which the
// comparison tells apart from null (`schema !== undefined`, `x ?? y`).
type jsonNull struct{}

var null = jsonNull{}

// parseDocument is JSON.parse with null kept apart from undefined.
func parseDocument(text string) (any, error) {
	if err := checkJSON(text); err != nil {
		return nil, err
	}
	value, err := jskit.JSONParse(text)
	if err != nil {
		return nil, err
	}
	return withNulls(value), nil
}

func withNulls(value any) any {
	switch typed := value.(type) {
	case nil:
		return null
	case record:
		typed.Each(func(key string, item any) { typed.Set(key, withNulls(item)) })
	case []any:
		for index, item := range typed {
			typed[index] = withNulls(item)
		}
	}
	return value
}

func asRecord(value any) (record, bool) {
	object, ok := value.(record)
	return object, ok && object != nil
}

// memberOf is value[key] for an object, undefined (nil) for anything else.
func memberOf(value any, key string) any {
	object, ok := asRecord(value)
	if !ok {
		return nil
	}
	result, _ := object.Get(key)
	return result
}

func hasOwn(value any, key string) bool {
	_, ok := ownMember(value, key)
	return ok
}

// ownMember is Object.hasOwn(value, key) and value[key] for an object or an array.
func ownMember(value any, key string) (any, bool) {
	switch typed := value.(type) {
	case record:
		if typed == nil {
			return nil, false
		}
		return typed.Get(key)
	case []any:
		if key == "length" {
			return float64(len(typed)), true
		}
		if index, ok := arrayIndex(key); ok && index < len(typed) {
			return typed[index], true
		}
	}
	return nil, false
}

// arrayIndex reads a property name that is an array index in its canonical spelling.
func arrayIndex(key string) (int, bool) {
	if key == "" || (len(key) > 1 && key[0] == '0') {
		return 0, false
	}
	index, err := strconv.ParseUint(key, 10, 32)
	if err != nil || index > 1<<32-2 {
		return 0, false
	}
	return int(index), true
}

// isRecord is `typeof value === 'object' && value !== null`: objects and arrays.
func isRecord(value any) bool {
	switch typed := value.(type) {
	case record:
		return typed != nil
	case []any:
		return true
	}
	return false
}

func nullish(value any) bool {
	return value == nil || value == null
}

// truthy is Boolean(value) for a parsed JSON value.
func truthy(value any) bool {
	switch typed := value.(type) {
	case nil, jsonNull:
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

type entry struct {
	key   string
	value any
}

// entriesOf is Object.entries(value ?? {}) for the objects and arrays a document holds.
func entriesOf(value any) []entry {
	switch typed := value.(type) {
	case record:
		if typed == nil {
			return nil
		}
		entries := make([]entry, 0, typed.Len())
		typed.Each(func(key string, item any) { entries = append(entries, entry{key: key, value: item}) })
		return entries
	case []any:
		entries := make([]entry, len(typed))
		for index, item := range typed {
			entries[index] = entry{key: strconv.Itoa(index), value: item}
		}
		return entries
	}
	return nil
}

func listOf(value any) []any {
	list, _ := value.([]any)
	return list
}

// jsString is String(value) for the values a template literal meets here.
func jsString(value any) string {
	switch typed := value.(type) {
	case nil:
		return "undefined"
	case jsonNull:
		return "null"
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case float64:
		return jskit.NumberToString(typed)
	case string:
		return typed
	case []any:
		parts := ""
		for index, item := range typed {
			if index > 0 {
				parts += ","
			}
			if !nullish(item) {
				parts += jsString(item)
			}
		}
		return parts
	}
	return "[object Object]"
}

// jsonNumber is a number as JSON.stringify writes it: a YAML .nan or .inf becomes null.
func jsonNumber(number float64) any {
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return nil
	}
	return number
}

// jsonValue makes a parsed value writable by jskit.JSONStringify, keys in their JavaScript order.
func jsonValue(value any) any {
	switch typed := value.(type) {
	case jsonNull:
		return nil
	case float64:
		return jsonNumber(typed)
	case record:
		object := rule.NewObject()
		typed.Each(func(key string, item any) { object.Set(key, jsonValue(item)) })
		return object
	case []any:
		items := make([]any, len(typed))
		for index, item := range typed {
			items[index] = jsonValue(item)
		}
		return items
	}
	return value
}

// stringify is JSON.stringify(value); undefined gives "undefined" as a template literal shows it.
func stringify(value any) string {
	if value == nil {
		return "undefined"
	}
	return jskit.JSONStringify(jsonValue(value))
}

// sortedKeyValue is the replacer of enumValueKey: every object with its keys sorted, as Object.fromEntries rebuilds
// it (array-index keys still come first, in numeric order).
func sortedKeyValue(value any) any {
	switch typed := value.(type) {
	case jsonNull:
		return nil
	case float64:
		return jsonNumber(typed)
	case record:
		keys := typed.Keys()
		sort.SliceStable(keys, func(left, right int) bool { return jskit.CompareStrings(keys[left], keys[right]) < 0 })
		var indexes, names []string
		for _, key := range keys {
			if _, ok := arrayIndex(key); ok {
				indexes = append(indexes, key)
			} else {
				names = append(names, key)
			}
		}
		sort.SliceStable(indexes, func(left, right int) bool {
			first, _ := arrayIndex(indexes[left])
			second, _ := arrayIndex(indexes[right])
			return first < second
		})
		object := rule.NewObject()
		for _, key := range append(indexes, names...) {
			item, _ := typed.Get(key)
			object.Set(key, sortedKeyValue(item))
		}
		return object
	case []any:
		items := make([]any, len(typed))
		for index, item := range typed {
			items[index] = sortedKeyValue(item)
		}
		return items
	}
	return value
}

// enumValueKey compares enum values whatever the key order of their objects.
func enumValueKey(value any) string {
	if value == nil {
		return "undefined"
	}
	return jskit.JSONStringify(sortedKeyValue(value))
}
