package maint

import (
	"sync/atomic"
	"testing"
)

// parallelEach must visit every index exactly once, whatever the count.
func TestParallelEachVisitsEveryIndexOnce(t *testing.T) {
	for _, count := range []int{0, 1, 2, 7, 500} {
		visits := make([]atomic.Int32, count)
		parallelEach(count, func(index int) { visits[index].Add(1) })
		for index := range visits {
			if got := visits[index].Load(); got != 1 {
				t.Fatalf("count %d: index %d visited %d times", count, index, got)
			}
		}
	}
}
