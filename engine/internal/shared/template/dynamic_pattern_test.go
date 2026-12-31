package template

import (
	"strconv"
	"strings"
	"testing"
)

func TestDynamicPatternBounds(t *testing.T) {
	const hot = "^onSelect$"
	first := DynamicPattern(hot)
	cold := DynamicPattern("^cold$")
	const churn = 256
	for index := range churn {
		DynamicPattern("field" + strconv.Itoa(index))
		if DynamicPattern(hot) != first {
			t.Fatal("evicted recently used pattern")
		}
	}
	if DynamicPattern("^cold$") == cold {
		t.Error("inactive expression was retained")
	}
	oversized := strings.Repeat("a", maxPatternBytes+1)
	compiled := DynamicPattern(oversized)
	if !compiled.MatchString(oversized) || compiled == DynamicPattern(oversized) {
		t.Error("oversized pattern should match without caching")
	}
}
