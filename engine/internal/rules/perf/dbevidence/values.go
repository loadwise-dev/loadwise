package dbevidence

import (
	"math"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// record is a parsed JSON object, keys in JavaScript order.
type record = *jskit.Map[string, any]

func asRecord(value any) (record, bool) {
	object, ok := value.(record)
	return object, ok && object != nil
}

// member is value[key] when value is an object; present says the key exists.
func member(value any, key string) (any, bool) {
	object, ok := asRecord(value)
	if !ok {
		return nil, false
	}
	return object.Get(key)
}

func memberOf(value any, key string) any {
	result, _ := member(value, key)
	return result
}

// truthy is Boolean(value) for a parsed JSON value; absent members read as nil.
func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case float64:
		return typed != 0 && !math.IsNaN(typed)
	case string:
		return typed != ""
	default:
		return true
	}
}

// toNumber is Number(value); present false stands for undefined.
func toNumber(value any, present bool) float64 {
	if !present {
		return math.NaN()
	}
	switch typed := value.(type) {
	case nil:
		return 0
	case bool:
		if typed {
			return 1
		}
		return 0
	case float64:
		return typed
	case string:
		return stringNumber(typed)
	case jsDate:
		return typed.ms
	case []any:
		switch len(typed) {
		case 0:
			return 0
		case 1:
			return toNumber(typed[0], true)
		}
	}
	return math.NaN()
}

func numberOf(value any) (float64, bool) {
	number, ok := value.(float64)
	return number, ok
}

// jsString is String(value) for the scalars a template literal meets here.
func jsString(value any, present bool) string {
	if !present {
		return "undefined"
	}
	switch typed := value.(type) {
	case nil:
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
		parts := make([]string, len(typed))
		for index, item := range typed {
			if item != nil {
				parts[index] = jsString(item, true)
			}
		}
		return strings.Join(parts, ",")
	case jsDate:
		return typed.String()
	}
	return "[object Object]"
}

// strictEqual is === between parsed JSON scalars; objects compare by identity.
func strictEqual(left any, right any) bool {
	switch typed := left.(type) {
	case float64:
		other, ok := right.(float64)
		return ok && typed == other
	case string:
		other, ok := right.(string)
		return ok && typed == other
	case bool:
		other, ok := right.(bool)
		return ok && typed == other
	case nil:
		return right == nil
	case record:
		other, ok := right.(record)
		return ok && typed == other
	}
	return false
}

// jsonValue makes a parsed value writable by jskit.JSONStringify and rule.Object: objects become *rule.Object and
// numbers JSON cannot hold become null, as JSON.stringify writes them.
func jsonValue(value any) any {
	switch typed := value.(type) {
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
	case float64:
		return finite(typed)
	case jsDate:
		if math.IsNaN(typed.ms) {
			return nil
		}
		return typed.String()
	}
	return value
}

// finite is a number as JSON.stringify writes it: NaN and the infinities become null.
func finite(number float64) any {
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return nil
	}
	return number
}

func stringify(value any) string {
	return jskit.JSONStringify(jsonValue(value))
}

// jsDate is a Date restored from the exporter's {$date} encoding; ms is NaN for an invalid date.
type jsDate struct{ ms float64 }

func (d jsDate) String() string {
	if math.IsNaN(d.ms) {
		return "Invalid Date"
	}
	return time.UnixMilli(int64(d.ms)).UTC().Format("2006-01-02T15:04:05.000Z")
}

// decodeInput undoes the exporter's jsonInput encoding: {$map} becomes an ordered entry list, {$date} a jsDate and
// {$number} the number it names.
func decodeInput(value any) any {
	switch typed := value.(type) {
	case record:
		if typed.Len() == 1 {
			if entries, ok := typed.Get("$map"); ok {
				return decodeEntries(entries)
			}
			if date, ok := typed.Get("$date"); ok {
				// An invalid Date serializes as {$date: null}.
				text, isText := date.(string)
				if !isText {
					return jsDate{ms: math.NaN()}
				}
				return jsDate{ms: dateValue(text, true)}
			}
			if text, ok := typed.Get("$number"); ok {
				if number, isText := text.(string); isText {
					return stringNumber(number)
				}
			}
		}
		decoded := jskit.NewMap[string, any]()
		typed.Each(func(key string, item any) { decoded.Set(key, decodeInput(item)) })
		return decoded
	case []any:
		items := make([]any, len(typed))
		for index, item := range typed {
			items[index] = decodeInput(item)
		}
		return items
	}
	return value
}

// entryList is a decoded Map: its entries in insertion order.
type entryList []mapEntry

type mapEntry struct {
	key   any
	value any
}

func decodeEntries(value any) entryList {
	raw, _ := value.([]any)
	entries := make(entryList, 0, len(raw))
	for _, item := range raw {
		pair, _ := item.([]any)
		if len(pair) != 2 {
			continue
		}
		entries = append(entries, mapEntry{key: decodeInput(pair[0]), value: decodeInput(pair[1])})
	}
	return entries
}

// stringNumber is Number(text).
func stringNumber(text string) float64 {
	number, ok := jskit.ToNumber(text)
	if !ok {
		return math.NaN()
	}
	return number
}

// dateValue is new Date(value).getTime() for the values a recorded Date field can hold.
func dateValue(value any, present bool) float64 {
	if !present {
		return math.NaN()
	}
	switch typed := value.(type) {
	case jsDate:
		return typed.ms
	case nil:
		return 0
	case float64:
		if math.IsNaN(typed) || math.Abs(typed) > 8.64e15 {
			return math.NaN()
		}
		return math.Trunc(typed) + 0
	case string:
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.000Z07:00", "2006-01-02"} {
			if parsed, err := time.Parse(layout, typed); err == nil {
				return float64(parsed.UnixMilli())
			}
		}
	}
	return math.NaN()
}
