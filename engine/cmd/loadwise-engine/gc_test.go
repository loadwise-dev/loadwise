package main

import (
	"runtime"
	"runtime/debug"
	"testing"
	"time"
)

func TestAvailableGCSettings(t *testing.T) {
	const gib = 1 << 30
	for _, scenario := range []struct {
		free             uint64
		engines, percent int
		limit, ceiling   int64
	}{
		{0, checkEngines, singleCheckGCPercent, singleCheckLimit, 32 * gib},
		{80 * gib, checkEngines, singleCheckGCPercent, singleCheckLimit, 32 * gib},
		{40 * gib, checkEngines, singleCheckGCPercent, singleCheckLimit, 20 * gib},
		{16 * gib, checkEngines, singleCheckGCPercent, singleCheckLimit, singleCheckLimit},
		{4 * gib, checkEngines, defaultGCPercent, 3 * gib, 3 * gib},
		{4 * gib, concurrentEngines, defaultGCPercent, 1.5 * gib, 1.5 * gib},
		{512 << 20, checkEngines, defaultGCPercent, 384 << 20, 384 << 20},
		{1, checkEngines, defaultGCPercent, 1, 1},
	} {
		percent, limit, ceiling := availableGCSettings(64*gib, scenario.free, scenario.engines)
		if percent != scenario.percent || limit != scenario.limit || ceiling != scenario.ceiling {
			t.Errorf("free=%d engines=%d got %d, %d, %d want %d, %d, %d", scenario.free, scenario.engines, percent, limit, ceiling, scenario.percent, scenario.limit, scenario.ceiling)
		}
	}
}

func TestScanGCSettings(t *testing.T) {
	const gib = 1 << 30
	cases := []struct {
		total       uint64
		engines     int
		wantPercent int
		wantLimit   int64
	}{
		{0, concurrentEngines, scanGCPercent, 0},
		{64 * gib, concurrentEngines, scanGCPercent, 16 * gib},
		{64 * gib, checkEngines, singleCheckGCPercent, 12 * gib},
		{32 * gib, concurrentEngines, scanGCPercent, 8 * gib},
		{32 * gib, checkEngines, singleCheckGCPercent, 12 * gib},
		{30 * gib, concurrentEngines, scanGCPercent, 7.5 * gib},
		{16 * gib, concurrentEngines, defaultGCPercent, 10.5 * gib},
		{16 * gib, checkEngines, defaultGCPercent, 14 * gib},
		{7 * gib, checkEngines, defaultGCPercent, 6 * gib},
		{4 * gib, checkEngines, defaultGCPercent, 3 * gib},
		{2 * gib, checkEngines, defaultGCPercent, gib},
		{3 * gib / 2, checkEngines, defaultGCPercent, gib},
		{gib, checkEngines, defaultGCPercent, 3 * gib / 4},
		{gib / 2, checkEngines, defaultGCPercent, 3 * gib / 8},
		{8 * gib, concurrentEngines, defaultGCPercent, 4.5 * gib},
		{4 * gib, concurrentEngines, defaultGCPercent, 1.5 * gib},
		{3 * gib, concurrentEngines, defaultGCPercent, gib},
		{2 * gib, concurrentEngines, defaultGCPercent, gib},
		{gib, concurrentEngines, defaultGCPercent, 3 * gib / 4},
		{gib / 2, concurrentEngines, defaultGCPercent, 3 * gib / 8},
	}
	for _, c := range cases {
		percent, limit := scanGCSettings(c.total, c.engines)
		if percent != c.wantPercent || limit != c.wantLimit {
			t.Errorf("scanGCSettings(%v GiB, %d engines) = %d, %d; want %d, %d", float64(c.total)/gib, c.engines, percent, limit, c.wantPercent, c.wantLimit)
		}
	}
}

func TestLimitForLiveHeap(t *testing.T) {
	const gib = 1 << 30
	cases := []struct{ live, limit, ceiling, want int64 }{
		{3 * gib, 12 * gib, 32 * gib, 12 * gib},
		{9 * gib, 12 * gib, 32 * gib, 18 * gib},
		{6 * gib, 20 * gib, 32 * gib, 20 * gib},
		{17 * gib, 12 * gib, 32 * gib, 32 * gib},
	}
	for _, c := range cases {
		if got := limitForLiveHeap(c.live, c.limit, c.ceiling); got != c.want {
			t.Errorf("limitForLiveHeap(%d, %d, %d) = %d; want %d", c.live, c.limit, c.ceiling, got, c.want)
		}
	}
}

func TestFollowLiveHeapRaisesTheLimitAfterACollection(t *testing.T) {
	const mib = 1 << 20
	previous := debug.SetMemoryLimit(64 * mib)
	defer debug.SetMemoryLimit(previous)
	followLiveHeap(64*mib, 1<<30)
	held := make([]byte, 100*mib)
	for range 100 {
		runtime.GC()
		if debug.SetMemoryLimit(-1) >= 200*mib {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := debug.SetMemoryLimit(-1); got < 200*mib {
		t.Errorf("limit = %d MiB with 100 MiB live; want at least 200", got/mib)
	}
	runtime.KeepAlive(held)
}
