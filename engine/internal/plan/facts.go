package plan

import (
	"runtime"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfcore"
)

// factFileReader reads and tests the inputs of an over-budget config for project-wide facts on parallel workers
// (more than the cores, since most of the time is file reads), and returns
// the reader the ordered perfcore.PlanConfigBatches pass then uses: the text of a fact file, and an empty text for
// any other input, which no fact pattern matches. The verdicts come from PlanConfigBatches itself, run on chunks of
// inputs with a 1-byte budget so it always tests them, so the patterns stay defined in one place.
func (run *sourceRun) factFileReader(inputs []string) func(file string) (string, bool) {
	workers := min(runtime.NumCPU(), 16, max(1, len(inputs)/64))
	chunk := (len(inputs) + workers - 1) / workers
	facts := make([]*jskit.Set[string], workers)
	var group sync.WaitGroup
	for worker := range workers {
		part := inputs[min(len(inputs), worker*chunk):min(len(inputs), (worker+1)*chunk)]
		group.Go(func() {
			retained := 0
			facts[worker] = perfcore.PlanConfigBatches(nil, perfcore.ConfigBatchPlanInput{
				Roots:         part,
				Inputs:        part,
				AllInputs:     jskit.NewSet[string](),
				PackageOf:     func(string) string { return "" },
				ReadFile:      run.readFile,
				SizeOf:        func(string) int { return 2 },
				Limit:         1,
				RetainedBytes: &retained,
			}).RetainedFacts
		})
	}
	group.Wait()
	found := make(map[string]bool)
	for _, set := range facts {
		for _, file := range set.Values() {
			found[file] = true
		}
	}
	return func(file string) (string, bool) {
		if found[file] {
			return run.readFile(file)
		}
		return "", true
	}
}
