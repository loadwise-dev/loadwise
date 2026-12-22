package main

import (
	"os"
	"runtime/debug"

	"github.com/loadwise-dev/loadwise/engine/internal/machine"
)

const (
	// scanGCPercent trades memory for collector time: a scan's process exits when the scan ends (a session returns
	// its heap between requests), and its live heap (parsed trees, checkers) is mostly garbage only at the end.
	scanGCPercent = 400
	// singleCheckGCPercent is used for one-shot `loadwise-engine check` runs on large-memory hosts, bounded by GOMEMLIMIT.
	singleCheckGCPercent = 1000
	// defaultGCPercent is Go's own default, for machines too small for scanGCPercent's heap growth.
	defaultGCPercent   = 100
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

// tuneGC sets the collector for a one-shot scan, unless GOGC or GOMEMLIMIT already choose (GOGC=off is the opt-in for
// no collection at all).
func tuneGC(engines int) {
	percent, limit := scanGCSettings(machine.TotalMemory(), engines)
	if _, set := os.LookupEnv("GOGC"); !set {
		debug.SetGCPercent(percent)
	}
	if _, set := os.LookupEnv("GOMEMLIMIT"); set {
		return
	}
	if limit > 0 {
		debug.SetMemoryLimit(limit)
	}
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
		percent = scanGCPercent
		if engines == checkEngines {
			percent = singleCheckGCPercent
		}
		return percent, int64(min(total/2, total-memoryReserve) / uint64(engines))
	}
	if engines == checkEngines {
		reserve := max(singleCheckReserve, total/8)
		return defaultGCPercent, int64(max(total-min(total, reserve), minimumMemoryLimit))
	}
	if total <= memoryReserve {
		return defaultGCPercent, minimumMemoryLimit
	}
	return defaultGCPercent, int64(max((total-memoryReserve)/4*3, minimumMemoryLimit))
}
