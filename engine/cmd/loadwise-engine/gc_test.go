package main

import "testing"

func TestScanGCSettings(t *testing.T) {
	const gib = 1 << 30
	cases := []struct {
		total       uint64
		wantPercent int
		wantLimit   int64
	}{
		{0, scanGCPercent, 0},
		{64 * gib, scanGCPercent, 16 * gib},
		{32 * gib, scanGCPercent, 8 * gib},
		{30 * gib, scanGCPercent, 7.5 * gib},
		{16 * gib, defaultGCPercent, 10.5 * gib},
		{8 * gib, defaultGCPercent, 4.5 * gib},
		{4 * gib, defaultGCPercent, 1.5 * gib},
		{3 * gib, defaultGCPercent, gib},
		{2 * gib, defaultGCPercent, gib},
		{gib, defaultGCPercent, gib},
	}
	for _, c := range cases {
		percent, limit := scanGCSettings(c.total)
		if percent != c.wantPercent || limit != c.wantLimit {
			t.Errorf("scanGCSettings(%v GiB) = %d, %d; want %d, %d", float64(c.total)/gib, percent, limit, c.wantPercent, c.wantLimit)
		}
	}
	if totalMemory() == 0 {
		t.Error("the total memory of this machine is unknown")
	}
}
