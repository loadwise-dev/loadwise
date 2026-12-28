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
	if !context.hasFixCoverageGap("app") {
		t.Fatal("hasFixCoverageGap = false")
	}
	if calls != 1 {
		t.Fatalf("CheckFolder ran %d times, want 1", calls)
	}
	context.hasFixCoverageGap("other")
	if calls != 2 {
		t.Fatalf("another folder must be examined again: %d calls", calls)
	}
}

// A folder that cannot be listed leaves fix coverage incomplete, and ends a check that needs its projects.
func TestFixFactsOfAFolderThatCannotBeListed(t *testing.T) {
	denied := errors.New("denied")
	context := &Context{Plan: &plan.Plan{CheckFolder: func(string) (workspace.CheckFolder, error) {
		return workspace.CheckFolder{}, denied
	}}}
	if !context.hasFixCoverageGap("app") {
		t.Error("hasFixCoverageGap = false")
	}
	if _, err := context.hasConventionalProjects("app"); !errors.Is(err, denied) {
		t.Errorf("hasConventionalProjects error = %v", err)
	}
}
