package formats

import (
	"math"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// jsString is String(value), as a template literal converts it.
func jsString(value jsv.Value) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case string:
		return typed
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case float64:
		return jskit.NumberToString(typed)
	case int:
		return jskit.NumberToString(float64(typed))
	case []any:
		parts := make([]string, len(typed))
		for index, item := range typed {
			parts[index] = joinPart(item)
		}
		return strings.Join(parts, ",")
	case *jsv.Object:
		return "[object Object]"
	}
	if jsv.IsUndefined(value) {
		return "undefined"
	}
	return ""
}

// joinPart is how Array.prototype.join writes one element: null and undefined as "".
func joinPart(value jsv.Value) string {
	if jsv.Nullish(value) {
		return ""
	}
	return jsString(value)
}

// record is isRecord: a non-null, non-array object.
func record(value jsv.Value) (*jsv.Object, bool) {
	object, ok := value.(*jsv.Object)
	return object, ok && object != nil
}

// positivePosition is a 1-based line or column, 1 when unknown.
func positivePosition(value jsv.Value) float64 {
	if number, ok := value.(float64); ok && !math.IsNaN(number) && !math.IsInf(number, 0) && number >= 1 {
		return math.Trunc(number)
	}
	return 1
}

const maxSafeInteger = 1<<53 - 1

// isSafeInteger is Number.isSafeInteger.
func isSafeInteger(value jsv.Value) (float64, bool) {
	number, ok := value.(float64)
	if !ok || math.IsNaN(number) || math.IsInf(number, 0) || number != math.Trunc(number) || math.Abs(number) > maxSafeInteger {
		return 0, false
	}
	return number, true
}

// knownPosition is a safe integer of at least 1; 0 stands for undefined.
func knownPosition(value jsv.Value) float64 {
	if number, ok := isSafeInteger(value); ok && number >= 1 {
		return number
	}
	return 0
}

func member(key string, value jsv.Value) jsv.Member { return jsv.Member{Key: key, Value: value} }

func object(members ...jsv.Member) *jsv.Object { return jsv.NewObject(members...) }

func text(value jsv.Value) *jsv.Object { return object(member("text", value)) }

// stableSort sorts with a JavaScript comparator; NaN results count as equal.
func stableSort[T any](items []T, compare func(left, right T) float64) {
	jskit.SortStable(items, func(left, right T) int {
		switch order := compare(left, right); {
		case order < 0:
			return -1
		case order > 0:
			return 1
		}
		return 0
	})
}
