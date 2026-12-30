package parallel

import (
	"runtime"
	"testing"
)

func TestForWaitsForAllWorkAndPropagatesFirstPanicByIndex(t *testing.T) {
	const firstFailure = 2
	const secondFailure = 5
	for _, workers := range []int{1, 3} {
		visits := make([]int, 12)
		laterPanicked := make(chan struct{})
		failure := func() (failure any) {
			defer func() { failure = recover() }()
			For(len(visits), workers, func(index int) {
				visits[index]++
				switch index {
				case firstFailure:
					if workers > 1 && runtime.GOMAXPROCS(0) > 1 {
						<-laterPanicked
					}
					panic(index)
				case secondFailure:
					defer close(laterPanicked)
					panic(index)
				}
			})
			return nil
		}()
		if failure != firstFailure {
			t.Errorf("%d workers returned panic %v, want %d", workers, failure, firstFailure)
		}
		for index, count := range visits {
			if count != 1 {
				t.Errorf("%d workers visited index %d %d times", workers, index, count)
			}
		}
	}
}

func BenchmarkFor(benchmark *testing.B) {
	const files = 16_384
	visits := make([]int, files)
	work := func(index int) { visits[index]++ }
	for benchmark.Loop() {
		For(len(visits), runtime.GOMAXPROCS(0), work)
	}
}
