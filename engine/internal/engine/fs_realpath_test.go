package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// countingRealpaths counts the realpath calls that reach the file system below scanFS.
type countingRealpaths struct {
	vfs.FS
	calls atomic.Int64
	gate  chan struct{}
}

func (fileSystem *countingRealpaths) Realpath(path string) string {
	fileSystem.calls.Add(1)
	if fileSystem.gate != nil {
		<-fileSystem.gate
	}
	return fileSystem.FS.Realpath(path)
}

func TestConcurrentRealpathsResolveOnce(t *testing.T) {
	directory := tspath.NormalizeSlashes(t.TempDir())
	inner := &countingRealpaths{FS: osvfs.FS(), gate: make(chan struct{})}
	fileSystem := newScanFS(inner)
	want := osvfs.FS().Realpath(directory)

	const callers = 16
	results := make([]string, callers)
	var started, finished sync.WaitGroup
	for index := range callers {
		started.Add(1)
		finished.Go(func() {
			started.Done()
			results[index] = fileSystem.Realpath(directory)
		})
	}
	started.Wait()
	close(inner.gate)
	finished.Wait()
	for index, resolved := range results {
		if resolved != want {
			t.Errorf("caller %d resolved %q, want %q", index, resolved, want)
		}
	}
	if calls := inner.calls.Load(); calls != 1 {
		t.Errorf("the file system resolved the path %d times, want once", calls)
	}
	if fileSystem.Realpath(directory) != want || inner.calls.Load() != 1 {
		t.Error("a later call must reuse the answer")
	}
}

func TestRealpathKeepsLinksAndMissingPaths(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		// Creating a symlink needs a privilege on Windows; a junction does not.
		if runtime.GOOS != "windows" {
			t.Skipf("this system cannot create a directory link: %v", err)
		}
		if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Skipf("this system cannot create a junction: %v %s", err, output)
		}
	}
	fileSystem := newScanFS(osvfs.FS())
	if got, want := fileSystem.Realpath(tspath.NormalizeSlashes(link)), osvfs.FS().Realpath(tspath.NormalizeSlashes(target)); got != want {
		t.Errorf("the link resolved to %q, want its target %q", got, want)
	}
	for _, path := range []string{
		tspath.NormalizeSlashes(link),
		tspath.NormalizeSlashes(filepath.Join(link, "missing")),
		tspath.NormalizeSlashes(filepath.Join(root, "absent")),
	} {
		if got, want := fileSystem.Realpath(path), osvfs.FS().Realpath(path); got != want {
			t.Errorf("Realpath(%q) = %q, want %q as the file system answers", path, got, want)
		}
	}
}

func TestRealpathUsesParentListingForNonSymlinks(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "a", "b", "c")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	hasLink := true
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS != "windows" {
			hasLink = false
		} else if _, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			hasLink = false
		}
	}

	inner := &countingRealpaths{FS: osvfs.FS()}
	fileSystem := newScanFS(inner)
	fileSystem.onDisk = true

	normRoot := tspath.NormalizeSlashes(root)
	normA := tspath.NormalizeSlashes(filepath.Join(root, "a"))
	normB := tspath.NormalizeSlashes(filepath.Join(root, "a", "b"))
	normC := tspath.NormalizeSlashes(nested)

	// Populate parent listings for root, a, and b.
	_ = fileSystem.GetAccessibleEntries(normRoot)
	_ = fileSystem.GetAccessibleEntries(normA)
	_ = fileSystem.GetAccessibleEntries(normB)

	wantC := osvfs.FS().Realpath(normC)
	if got := fileSystem.Realpath(normC); got != wantC {
		t.Fatalf("Realpath(%q) = %q, want %q", normC, got, wantC)
	}
	if calls := inner.calls.Load(); calls != 1 {
		t.Fatalf("expected 1 underlying Realpath call (for root), got %d", calls)
	}

	if hasLink {
		normLink := tspath.NormalizeSlashes(link)
		wantLink := osvfs.FS().Realpath(tspath.NormalizeSlashes(target))
		if got := fileSystem.Realpath(normLink); got != wantLink {
			t.Fatalf("Realpath(link %q) = %q, want %q", normLink, got, wantLink)
		}
		if calls := inner.calls.Load(); calls != 2 {
			t.Fatalf("expected symlink to fall back to underlying Realpath (2 total), got %d", calls)
		}
	}
}

func TestRealpathPanicReachesEveryCaller(t *testing.T) {
	fileSystem := newScanFS(osvfs.FS())
	for attempt := range 2 {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("attempt %d: a relative path must panic as the file system does", attempt)
				}
			}()
			fileSystem.Realpath("relative/path")
		}()
	}
}
