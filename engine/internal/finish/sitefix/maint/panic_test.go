package maint

import (
	"sync/atomic"
	"testing"
)

func TestParallelEachPropagatesWorkerPanic(t *testing.T) {
	var completed atomic.Int32
	defer func() {
		if got := recover(); got != 1 {
			t.Errorf("caller caught %v, want the first failure in file order", got)
		}
		if got := completed.Load(); got != 6 {
			t.Errorf("got %d successful visits before rethrow, want 6", got)
		}
	}()
	parallelEach(8, func(index int) {
		if index == 1 || index == 5 {
			panic(index)
		}
		completed.Add(1)
	})
}
