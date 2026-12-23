// Package parallel runs indexed work while retaining the caller's panic handling.
package parallel

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// For waits for all items before propagating the first panic in input order.
// Workers write to separate slots, so no failure races another.
func For(count, workers int, work func(index int)) {
	if count <= 1 {
		for index := range count {
			work(index)
		}
		return
	}
	failures := make([]any, count)
	var next atomic.Int64
	var wait sync.WaitGroup
	for range max(1, min(count, workers, runtime.GOMAXPROCS(0))) {
		wait.Go(func() {
			for index := int(next.Add(1)) - 1; index < count; index = int(next.Add(1)) - 1 {
				func() {
					defer func() { failures[index] = recover() }()
					work(index)
				}()
			}
		})
	}
	wait.Wait()
	for _, failure := range failures {
		if failure != nil {
			panic(failure)
		}
	}
}
