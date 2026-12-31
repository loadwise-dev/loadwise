package main

import (
	"slices"
	"testing"
)

func TestTuiOptionIsDroppedOnlyBeforeTheEndOfOptions(t *testing.T) {
	got := withoutTui([]string{"--tui", "project", "--tui", "--", "--tui"})
	if want := []string{"project", "--", "--tui"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}
