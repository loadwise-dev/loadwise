// Package parallel runs indexed work while retaining the caller's panic handling.
package parallel

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// For waits for all items before propagating the first panic in input order.
func For(count, workers int, work func(index int)) {
	if count <= 1 {
		for index := range count {
			work(index)
		}
		return
	}
	var first earliestPanic
	var next atomic.Int64
	var wait sync.WaitGroup
	for range max(1, min(count, workers, runtime.GOMAXPROCS(0))) {
		wait.Go(func() {
			for index := int(next.Add(1)) - 1; index < count; index = int(next.Add(1)) - 1 {
				func() {
					defer first.capture(index)
					work(index)
				}()
			}
		})
	}
	wait.Wait()
	if first.value != nil {
		panic(first.value)
	}
}

// Keep one panic regardless of input size. Successful tasks never take the lock.
type earliestPanic struct {
	mutex sync.Mutex
	index int
	value any
}

func (first *earliestPanic) capture(index int) {
	if failure := recover(); failure != nil {
		first.mutex.Lock()
		if first.value == nil || index < first.index {
			first.index, first.value = index, failure
		}
		first.mutex.Unlock()
	}
}
