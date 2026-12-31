package parallel

import (
	"sync"
	"sync/atomic"
)

// Group is a sync.WaitGroup for work that may panic. A panic that leaves a goroutine ends the process and takes every
// report with it, so Wait raises the panic of the work started first on the goroutine that waits, where the part of
// the check that asked for the work contains it.
type Group struct {
	wait    sync.WaitGroup
	started atomic.Int64
	first   earliestPanic
}

func (group *Group) Go(work func()) {
	index := int(group.started.Add(1))
	group.wait.Go(func() {
		defer group.first.capture(index)
		work()
	})
}

func (group *Group) Wait() {
	group.wait.Wait()
	if group.first.value != nil {
		panic(group.first.value)
	}
}
