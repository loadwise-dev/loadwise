package files

import "testing"

func TestAFolderWalkThatPanicsLeavesTheListingToGit(t *testing.T) {
	// One slot: a walk that kept it would block the next.
	walk := &othersWalk{root: t.TempDir(), semaphore: make(chan struct{}, 1)}
	for range 2 {
		walk.unsupported.Store(false)
		walk.folder("", nil)
		walk.group.Wait()
		if !walk.unsupported.Load() {
			t.Fatal("the walk that failed was taken for a complete one")
		}
	}
}
