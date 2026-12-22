package main

import "testing"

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
		{64 * gib, checkEngines, singleCheckGCPercent, 32 * gib},
		{32 * gib, concurrentEngines, scanGCPercent, 8 * gib},
		{32 * gib, checkEngines, singleCheckGCPercent, 16 * gib},
		{30 * gib, concurrentEngines, scanGCPercent, 7.5 * gib},
		{16 * gib, concurrentEngines, defaultGCPercent, 10.5 * gib},
		{16 * gib, checkEngines, defaultGCPercent, 14 * gib},
		{7 * gib, checkEngines, defaultGCPercent, 6 * gib},
		{4 * gib, checkEngines, defaultGCPercent, 3 * gib},
		{2 * gib, checkEngines, defaultGCPercent, gib},
		{gib / 2, checkEngines, defaultGCPercent, gib},
		{8 * gib, concurrentEngines, defaultGCPercent, 4.5 * gib},
		{4 * gib, concurrentEngines, defaultGCPercent, 1.5 * gib},
		{3 * gib, concurrentEngines, defaultGCPercent, gib},
		{2 * gib, concurrentEngines, defaultGCPercent, gib},
		{gib, concurrentEngines, defaultGCPercent, gib},
	}
	for _, c := range cases {
		percent, limit := scanGCSettings(c.total, c.engines)
		if percent != c.wantPercent || limit != c.wantLimit {
			t.Errorf("scanGCSettings(%v GiB, %d engines) = %d, %d; want %d, %d", float64(c.total)/gib, c.engines, percent, limit, c.wantPercent, c.wantLimit)
		}
	}
}
