package system

import (
	"slices"
	"testing"
)

func TestEnteredArgumentsKeepWhatIsNotAnExistingPath(t *testing.T) {
	args := []string{"check", "--changed-since", "HEAD~1", "--baseline=missing~1/base.json", "origin/main~2", "--ignore", "src/**"}
	if got := EnteredArguments(args); !slices.Equal(got, args) {
		t.Fatalf("got %q, want %q", got, args)
	}
}
