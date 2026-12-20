package migrations

import (
	"math"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// Accessors for a libpg-query parse tree as JSON.parse returns it (objects keep their key order): `node?.a?.b`.

func field(value any, keys ...string) any {
	for _, key := range keys {
		object, ok := value.(*jskit.Map[string, any])
		if !ok {
			return nil
		}
		value, _ = object.Get(key)
	}
	return value
}

func items(value any) []any {
	list, _ := value.([]any)
	return list
}

func stringOf(value any) (string, bool) {
	text, ok := value.(string)
	return text, ok
}

// truthy is JavaScript truthiness of a JSON value.
func truthy(value any) bool {
	switch value := value.(type) {
	case nil:
		return false
	case bool:
		return value
	case string:
		return value != ""
	case float64:
		return value != 0 && !math.IsNaN(value)
	}
	return true
}

// optionalText is a string property that is undefined when absent.
func optionalText(value any) text {
	if value, ok := stringOf(value); ok {
		return someText(value)
	}
	return text{}
}

// nullableText is `value ?? null` of a string property.
func nullableText(value any) text {
	if value, ok := stringOf(value); ok {
		return someText(value)
	}
	return nullValue
}

// firstKey is Object.keys(value)[0].
func firstKey(value any) (string, bool) {
	object, ok := value.(*jskit.Map[string, any])
	if !ok || object.Len() == 0 {
		return "", false
	}
	return object.Keys()[0], true
}

func last(list []any, fromEnd int) any {
	if fromEnd > len(list) {
		return nil
	}
	return list[len(list)-fromEnd]
}
