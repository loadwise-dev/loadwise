package files

import "testing"

func TestAFolderWalkThatPanicsLeavesTheListingToGit(t *testing.T) {
	// One slot: a walk that kept it would block the next.
	walk := &othersWalk{root: t.TempDir(), semaphore: make(chan struct{}, 1)}
	for range 2 {
		// A tree without its map panics on the first folder it remembers. A nil tree would too, but recovering from a
		// nil pointer ends the process on some Windows machines (golang/go#81238).
		walk.tree = NewWorkingTree()
		walk.tree.dirs = nil
		walk.unsupported.Store(false)
		walk.folder("", nil)
		walk.group.Wait()
		if !walk.unsupported.Load() {
			t.Fatal("the walk that failed was taken for a complete one")
		}
	}
}
