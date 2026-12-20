package analysismodule

import (
	"math"

	"github.com/loadwise-dev/loadwise/engine/internal/yamlkit"
)

// manifestIds returns ok=false on parse failure and an empty set for a valid manifest with no listed IDs.
func manifestIds(text string) (map[int]bool, bool) {
	maxAliasCount := 0
	parsed, err := yamlkit.Parse(text, nil, &yamlkit.ToJSOptions{MaxAliasCount: &maxAliasCount})
	if err != nil {
		return nil, false
	}
	ids := map[int]bool{}
	manifest, ok := parsed.(*yamlkit.Object)
	if !ok {
		return ids, true
	}
	rawFixes, _ := manifest.Get("fixes")
	fixes, _ := rawFixes.([]any)
	for _, item := range fixes {
		fix, ok := item.(*yamlkit.Object)
		if !ok {
			continue
		}
		rawID, _ := fix.Get("id")
		identifier, numeric := rawID.(float64)
		explanation, _ := fix.Get("explanation")
		_, hasText := explanation.(string)
		if numeric && isSafeInteger(identifier) && hasText {
			ids[int(identifier)] = true
		}
	}
	return ids, true
}

// isSafeInteger is `Number.isSafeInteger(number)`.
func isSafeInteger(number float64) bool {
	return !math.IsNaN(number) && !math.IsInf(number, 0) && number == math.Trunc(number) && math.Abs(number) <= 9007199254740991
}
