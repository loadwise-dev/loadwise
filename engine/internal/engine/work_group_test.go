package engine

import (
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

// patches/0006-bounded-work-group.patch: a program queues a function per file and import.
func TestTheCompilerLoadsAProgramOnABoundedNumberOfGoroutines(t *testing.T) {
	const functions = 2000
	var ran, running, most atomic.Int64
	group := core.NewWorkGroup(false)
	for range functions {
		group.Queue(func() {
			now := running.Add(1)
			for seen := most.Load(); now > seen && !most.CompareAndSwap(seen, now); seen = most.Load() {
			}
			time.Sleep(time.Microsecond)
			ran.Add(1)
			running.Add(-1)
		})
	}
	// A running function may queue more, as an import does.
	group.Queue(func() { group.Queue(func() { ran.Add(1) }) })
	group.RunAndWait()
	if ran.Load() != functions+1 {
		t.Fatalf("%d functions ran, want %d", ran.Load(), functions+1)
	}
	if limit := int64(2 * runtime.GOMAXPROCS(0)); most.Load() > limit {
		t.Fatalf("%d functions ran at once, want at most %d", most.Load(), limit)
	}
}
