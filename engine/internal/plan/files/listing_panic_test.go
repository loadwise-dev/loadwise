package files

import (
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// A listing that panicked must neither pass for an empty folder nor keep the next caller waiting for its lock.
func TestAPanickedListingPanicsForEveryCaller(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runCommand(t, root, "git", "init", "-q")
	tree := NewWorkingTree()
	runs := 0
	tree.listings[filepath.Clean(root)] = &listing{result: sync.OnceValue(func() gitResult {
		runs++
		panic("injected")
	})}
	source := WorkspaceSource(root, tree)
	for call := range 3 {
		answered := make(chan any, 1)
		go func() {
			defer func() { answered <- recover() }()
			source.GitEntries(root)
		}()
		select {
		case failure := <-answered:
			if failure != "injected" {
				t.Fatalf("call %d ended with %v", call, failure)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("call %d waits for a listing that failed", call)
		}
	}
	if runs != 1 {
		t.Errorf("the listing ran %d times", runs)
	}
}
