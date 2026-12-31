package parallel

import (
	"sync/atomic"
	"testing"
)

func TestGroupWaitsForAllWorkAndRaisesThePanicOfTheEarliest(t *testing.T) {
	var group Group
	var finished atomic.Int64
	laterPanicked := make(chan struct{})
	group.Go(func() { finished.Add(1) })
	group.Go(func() {
		<-laterPanicked
		panic("earlier")
	})
	group.Go(func() {
		defer close(laterPanicked)
		panic("later")
	})
	group.Go(func() {
		<-laterPanicked
		finished.Add(1)
	})
	defer func() {
		if failure := recover(); failure != "earlier" || finished.Load() != 2 {
			t.Errorf("Wait raised %v after %d finished, want the panic of the earliest after 2", failure, finished.Load())
		}
	}()
	group.Wait()
	t.Error("Wait raised nothing")
}
