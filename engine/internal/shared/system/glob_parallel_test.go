package system

import (
	"sync"
	"testing"
)

func TestConcurrentGlobTransitions(t *testing.T) {
	pattern := GlobExpression("src/**/*.ts")
	var workers sync.WaitGroup
	for index := range 16 {
		workers.Go(func() {
			for offset := range 128 {
				prefix := "src/library/" + string(rune(0x10000+index*128+offset))
				if !pattern.Test(prefix+".ts") || pattern.Test(prefix+".js") || !pattern.Test("src/lib/base.ts") {
					t.Errorf("incorrect match for %q", prefix)
					return
				}
			}
		})
	}
	workers.Wait()
}

func BenchmarkParallelGlob(b *testing.B) {
	pattern := GlobExpression("src/**/*.ts")
	b.RunParallel(func(worker *testing.PB) {
		for worker.Next() {
			pattern.Test("src/library/nested/implementation.ts")
		}
	})
}
