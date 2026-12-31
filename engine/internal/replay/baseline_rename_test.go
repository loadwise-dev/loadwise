package replay

import "testing"

// `check --baseline` asks git these two questions before it lets a renamed file's entry hide a finding
// (internal/checkrun/baseline_renames.go). Neither can be asked again cheaply, so a run that asked them is never stored,
// and no commit, `git mv` or `git add` can leave it behind. A run that did not ask them had no new finding beside an
// entry whose file was gone, which only a change to the recorded files can alter.
func TestARunThatLookedForRenamesIsNeverStored(t *testing.T) {
	for name, args := range map[string][]string{
		"the baseline's last commit": {"log", "-1", "--no-show-signature", "--format=%H", "--", "loadwise-baseline.json"},
		"the renamed files": {"diff", "--name-status", "-z", "--find-renames", "--diff-filter=R", "--relative", "--no-ext-diff",
			"--end-of-options", "HEAD", "--"},
	} {
		t.Run(name, func(t *testing.T) {
			sim := newSimulation(t)
			useFakeGit(t, "")
			sim.mustRefuse(func() { askGit(sim, args...) }, "cannot follow")
		})
	}
}
