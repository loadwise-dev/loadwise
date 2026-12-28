package main

import (
	"os"
	"runtime"
	"runtime/debug"
	"runtime/metrics"

	"github.com/loadwise-dev/loadwise/engine/internal/machine"
)

const (
	// scanGCPercent trades memory for collector time: a scan's process exits when the scan ends (a session returns
	// its heap between requests), and its live heap (parsed trees, checkers) is mostly garbage only at the end.
	scanGCPercent = 400
	// singleCheckGCPercent is used for one-shot `loadwise-engine check` runs on large-memory hosts, bounded by GOMEMLIMIT.
	singleCheckGCPercent = 1000
	// defaultGCPercent is Go's own default, for machines too small for scanGCPercent's heap growth.
	defaultGCPercent = 100
	// singleCheckLimit is where a one-shot check on a large machine stops growing its heap. The largest repositories
	// measured hold under 6 GB of live data, so more room only delays collections: a run that filled 32 GB took no less
	// time than one kept to 8 GB.
	singleCheckLimit = 12 << 30
	// liveHeapRoom is how many times the live heap the limit must hold. Below it the collector runs back to back.
	liveHeapRoom       = 2
	minimumMemoryLimit = 1 << 30
	// memoryReserve is left to the system and to Node.
	memoryReserve = 2 << 30
	// singleCheckReserve is what a one-shot check leaves to the system on a smaller machine, or an eighth of the
	// machine when that is more: the check is one process beside an idle launcher.
	singleCheckReserve = 1 << 30
	// largeMemory is where scanGCPercent starts to pay: each engine's limit (a quarter of the machine) is then about
	// twice the live heap of a large program scan. A 32 GB machine reports slightly less than 32 GiB.
	largeMemory = 30 << 30
	// concurrentEngines: during a check Node runs the maintainability scan beside the program scan, each in its own
	// engine process. `loadwise-engine check` runs both in one process (checkEngines).
	concurrentEngines = 2
	checkEngines      = 1
)

// Free memory can lower the scan budget, never raise it. The small-machine policy may allow more than
// the large-machine cap, so applying it to free memory alone would sometimes do the opposite.
func availableGCSettings(total, free uint64, engines int) (percent int, limit, ceiling int64) {
	percent, limit = scanGCSettings(total, engines)
	if free > 0 && free < total {
		freePercent, freeLimit := scanGCSettings(free, engines)
		if freeLimit < limit {
			percent, limit = freePercent, freeLimit
		}
		total = free
	}
	ceiling = limit
	if percent == singleCheckGCPercent {
		ceiling = max(limit, int64(total/2))
	}
	return percent, limit, ceiling
}

// tuneGC sets the collector for a one-shot scan, unless GOGC or GOMEMLIMIT already choose (GOGC=off is the opt-in for
// no collection at all).
func tuneGC(engines int) {
	percent, limit, ceiling := availableGCSettings(machine.TotalMemory(), machine.FreeMemory(), engines)
	if _, set := os.LookupEnv("GOGC"); !set {
		debug.SetGCPercent(percent)
	}
	if _, set := os.LookupEnv("GOMEMLIMIT"); set {
		return
	}
	if limit > 0 {
		debug.SetMemoryLimit(limit)
	}
	if ceiling > limit {
		followLiveHeap(limit, ceiling)
	}
}

// followLiveHeap raises the limit, up to ceiling, when a project holds more live data than the limit has room for.
// The runtime calls the finalizer of an unreachable object after each collection, which is when the live heap is known.
func followLiveHeap(limit int64, ceiling int64) {
	type collection struct{ _ *byte }
	runtime.SetFinalizer(&collection{}, func(*collection) {
		sample := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
		metrics.Read(sample)
		raised := limitForLiveHeap(int64(sample[0].Value.Uint64()), limit, ceiling)
		if raised > limit {
			debug.SetMemoryLimit(raised)
		}
		if raised < ceiling {
			followLiveHeap(raised, ceiling)
		}
	})
}

func limitForLiveHeap(live int64, limit int64, ceiling int64) int64 {
	return min(max(limit, live*liveHeapRoom), ceiling)
}

// scanGCSettings is the GOGC and the memory limit of one engine process among engines; the limit is 0 when the total is unknown.
//
// On a large machine the limit is a soft ceiling that keeps scanGCPercent from growing the heap past half of the
// machine's memory, shared between the engine processes of a check. On a smaller one that share falls below the live
// heap of a large scan and the collector runs back to back, so the engine keeps Go's GOGC and each process may use
// three quarters of what the reserve leaves: the maintainability scan's heap is a fraction of the program scan's.
// A one-shot check holds both scans in one heap, and a lower limit than it needs only makes the collector run back to
// back (a large repository's check took twice as long on a 7 GB runner), so it gets all but singleCheckReserve.
func scanGCSettings(total uint64, engines int) (percent int, limit int64) {
	if total == 0 {
		return scanGCPercent, 0
	}
	if total >= largeMemory {
		if engines == checkEngines {
			return singleCheckGCPercent, singleCheckLimit
		}
		return scanGCPercent, int64(min(total/2, total-memoryReserve) / uint64(engines))
	}
	if total <= memoryReserve {
		// A full cgroup reports one byte of headroom. Rounding down to zero would disable the limit.
		return defaultGCPercent, int64(max(1, min(minimumMemoryLimit, total*3/4)))
	}
	if engines == checkEngines {
		reserve := max(singleCheckReserve, total/8)
		return defaultGCPercent, int64(total - reserve)
	}
	return defaultGCPercent, int64(max((total-memoryReserve)/4*3, minimumMemoryLimit))
}
