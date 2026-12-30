package jskit

import (
	"slices"
	"testing"
)

func TestSetAllPreservesLiveOrderAndSupportsEarlyExit(t *testing.T) {
	values := NewSet(1, 2, 3)
	var visited []int
	for value := range values.All {
		visited = append(visited, value)
		values.Delete(2)
		values.Add(4)
		if value == 3 {
			break
		}
	}
	if !slices.Equal(visited, []int{1, 3}) || !slices.Equal(slices.Collect(values.All), values.Values()) {
		t.Fatal("iteration lost insertion order or ignored early exit")
	}
}
