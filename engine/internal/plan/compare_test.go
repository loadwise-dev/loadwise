package plan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// parseRequest parses a request as JSON.parse does, keeping each object's key order.
func parseRequest(text []byte) (any, error) {
	return jskit.JSONParse(string(text))
}

// withoutPolyglot replaces payload.polyglot of every scan with null: the polyglot analysis is a hook this package
// does not compute.
func withoutPolyglot(request any) {
	object, ok := request.(*jskit.Map[string, any])
	if !ok {
		return
	}
	scans, _ := object.Get("scans")
	items, _ := scans.([]any)
	for _, item := range items {
		scan, ok := item.(*jskit.Map[string, any])
		if !ok {
			continue
		}
		payload, _ := scan.Get("payload")
		if payload, ok := payload.(*jskit.Map[string, any]); ok && payload.Has("polyglot") {
			payload.Set("polyglot", nil)
		}
	}
}

// firstDifference describes where two parsed JSON values first differ, comparing object keys in order; "" when
// they are identical.
func firstDifference(path string, want, got any) string {
	switch wanted := want.(type) {
	case *jskit.Map[string, any]:
		gotten, ok := got.(*jskit.Map[string, any])
		if !ok {
			return fmt.Sprintf("%s: want an object, got %s", path, brief(got))
		}
		wantKeys, gotKeys := wanted.Keys(), gotten.Keys()
		if !slices.Equal(wantKeys, gotKeys) {
			return fmt.Sprintf("%s: keys\n  want %v\n  got  %v", path, wantKeys, gotKeys)
		}
		for _, key := range wantKeys {
			wantValue, _ := wanted.Get(key)
			gotValue, _ := gotten.Get(key)
			if difference := firstDifference(path+"."+key, wantValue, gotValue); difference != "" {
				return difference
			}
		}
	case []any:
		gotten, ok := got.([]any)
		if !ok {
			return fmt.Sprintf("%s: want an array, got %s", path, brief(got))
		}
		for index := range min(len(wanted), len(gotten)) {
			if difference := firstDifference(fmt.Sprintf("%s[%d]", path, index), wanted[index], gotten[index]); difference != "" {
				return difference
			}
		}
		if len(wanted) != len(gotten) {
			return fmt.Sprintf("%s: want %d items, got %d", path, len(wanted), len(gotten))
		}
	default:
		if want != got {
			return fmt.Sprintf("%s: want %s, got %s", path, brief(want), brief(got))
		}
	}
	return ""
}

func brief(value any) string {
	text := jskit.JSONStringify(value)
	if len(text) > 300 {
		text = text[:300] + "..."
	}
	return strings.ReplaceAll(text, "\n", " ")
}

// compareRequests compares two request texts as parsed JSON with key order; "" when identical.
func compareRequests(want, got []byte, ignorePolyglot bool) string {
	wantValue, err := parseRequest(want)
	if err != nil {
		return "captured request: " + err.Error()
	}
	gotValue, err := parseRequest(got)
	if err != nil {
		return "planned request: " + err.Error()
	}
	if ignorePolyglot {
		withoutPolyglot(wantValue)
		withoutPolyglot(gotValue)
	}
	return firstDifference("request", wantValue, gotValue)
}
