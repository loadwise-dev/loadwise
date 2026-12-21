package checkrun

import (
	"errors"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
)

func TestFixFactsExamineTheCheckedFolderOnce(t *testing.T) {
	calls := 0
	context := &Context{Plan: &plan.Plan{CheckFolder: func(string) (workspace.CheckFolder, error) {
		calls++
		return workspace.CheckFolder{ConventionalProjects: true, CoverageGap: true}, nil
	}}}
	conventional, err := context.hasConventionalProjects("app")
	if err != nil || !conventional {
		t.Fatalf("hasConventionalProjects = %v, %v", conventional, err)
	}
	gap, err := context.hasFixCoverageGap("app")
	if err != nil || !gap {
		t.Fatalf("hasFixCoverageGap = %v, %v", gap, err)
	}
	if calls != 1 {
		t.Fatalf("CheckFolder ran %d times, want 1", calls)
	}
	if _, err := context.hasFixCoverageGap("other"); err != nil || calls != 2 {
		t.Fatalf("another folder must be examined again: %d calls, %v", calls, err)
	}
}

func TestFixFactsRepeatAFailedListing(t *testing.T) {
	context := &Context{Plan: &plan.Plan{CheckFolder: func(string) (workspace.CheckFolder, error) {
		return workspace.CheckFolder{}, errors.New("denied")
	}}}
	for range 2 {
		var notCovered *Unsupported
		if _, err := context.hasFixCoverageGap("app"); !errors.As(err, &notCovered) {
			t.Fatalf("hasFixCoverageGap error = %v, want the unsupported fallback", err)
		}
	}
}
