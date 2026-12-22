package engine

import (
	"math"
	"runtime"
	"runtime/debug"
	"runtime/metrics"

	"github.com/loadwise-dev/loadwise/engine/internal/machine"
)

// A fork's checker holds the types of its shard's files and of the declarations they reach, which every fork of the
// program may reach again. On Twenty (five programs of 6 to 25 MB of input analysed at once) each live fork added
// 30 to 65 MB to the peak working set, about two bytes per byte of the program's input; the estimate doubles that.
const (
	forkBaseBytes              = 16 << 20
	forkHeapBytesPerSourceByte = 4
)

// forkMemoryShare of the free memory may go to forks: the rest is left to the system, the other processes and the
// heap the scan grows without them.
const forkMemoryShare = 0.6

// estimatedForkBytes is the memory one fork of a program with sourceBytes of input is expected to take.
func estimatedForkBytes(sourceBytes int) int64 {
	return forkBaseBytes + int64(sourceBytes)*forkHeapBytesPerSourceByte
}

// programsAtOnce is how many of the request's programs Run analyses at once.
func (r *scanRun) programsAtOnce() int {
	concurrency := r.request.Concurrency
	if concurrency <= 0 {
		concurrency = runtime.GOMAXPROCS(0)
	}
	return max(1, min(concurrency, len(r.request.Jobs)))
}

// programShardBudget is one program's share of the cores and of the memory left for forks, among programs analysed at
// once. Splitting the cores keeps the programs' shards from outnumbering the slots: an extra fork repeats the checker
// work of the declarations its files reach, and a shard waiting for a slot saves nothing.
func programShardBudget(programs int) shardBudget {
	programs = max(1, programs)
	budget := shardBudget{cores: max(1, cap(analysisSlots())/programs), forkBytes: -1}
	if free := forkMemory(); free >= 0 {
		budget.forkBytes = free / int64(programs)
	}
	return budget
}

// forkMemory is the memory the process may give forks now: forkMemoryShare of the free physical memory, within the
// headroom under the Go memory limit (tuneGC's budget). It is -1 when neither is known.
func forkMemory() int64 {
	available := int64(-1)
	if free := machine.FreeMemory(); free > 0 {
		available = int64(float64(free) * forkMemoryShare)
	}
	if limit := debug.SetMemoryLimit(-1); limit < math.MaxInt64 {
		headroom := max(0, limit-int64(processMemoryBytes()))
		if available < 0 || headroom < available {
			available = headroom
		}
	}
	return available
}

// processMemoryBytes is the memory the memory limit counts: what the Go runtime has mapped and not returned.
func processMemoryBytes() uint64 {
	samples := []metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
	metrics.Read(samples)
	if samples[0].Value.Kind() != metrics.KindUint64 || samples[1].Value.Kind() != metrics.KindUint64 {
		return 0
	}
	return samples[0].Value.Uint64() - samples[1].Value.Uint64()
}
