package core

import (
	"context"
	"sync/atomic"
	"testing"
)

func raised(wait func()) (failure any) {
	defer func() { failure = recover() }()
	wait()
	return nil
}

func TestLoadwiseGroupsRaiseAPanicWhereTheyAreWaitedFor(t *testing.T) {
	const functions = 100
	work := func(ran *atomic.Int64, index int) {
		if index == 3 {
			panic("broken function")
		}
		ran.Add(1)
	}
	var ran atomic.Int64
	group := NewWorkGroup(false)
	for index := range functions {
		group.Queue(func() { work(&ran, index) })
	}
	if failure := raised(group.RunAndWait); failure != "broken function" || ran.Load() != functions-1 {
		t.Errorf("work group: raised %v after %d functions", failure, ran.Load())
	}
	ran.Store(0)
	throttled := NewThrottleGroup(context.Background(), make(chan struct{}, 2))
	for index := range functions {
		throttled.Go(func() error { work(&ran, index); return nil })
	}
	if failure := raised(func() { _ = throttled.Wait() }); failure != "broken function" || ran.Load() != functions-1 {
		t.Errorf("throttled group: raised %v after %d functions", failure, ran.Load())
	}
}
