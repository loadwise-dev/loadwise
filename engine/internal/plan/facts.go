package plan

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfcore"
)

// Check facts in parallel. Only the ordered pass needs to group files and plan batches.
func (run *sourceRun) factFileMatcher(inputs []string) func(file string) bool {
	workers := min(runtime.GOMAXPROCS(0), 16, max(1, len(inputs)/64))
	// Large sources often cluster in one package. Share the remaining work
	// as readers finish instead of assigning a whole directory to one reader.
	const chunkSize = 32
	var next atomic.Int64
	facts := make([][]string, workers)
	var group sync.WaitGroup
	var failed atomic.Value
	for worker := range workers {
		group.Go(func() {
			// A panic here would end the process; the caller raises it again, where it is contained.
			defer func() {
				if recovered := recover(); recovered != nil {
					DebugDetails(run.getenv)
					failed.Store(fmt.Sprint(recovered))
				}
			}()
			var matches []string
			for {
				start := int(next.Add(chunkSize)) - chunkSize
				if start >= len(inputs) {
					break
				}
				for _, file := range inputs[start:min(start+chunkSize, len(inputs))] {
					if perfcore.IsProjectFactFile(file, run.readFile) {
						matches = append(matches, file)
					}
				}
			}
			facts[worker] = matches
		})
	}
	group.Wait()
	if message := failed.Load(); message != nil {
		panic(message)
	}
	found := make(map[string]bool)
	for _, matches := range facts {
		for _, file := range matches {
			found[file] = true
		}
	}
	return func(file string) bool {
		return found[file]
	}
}
