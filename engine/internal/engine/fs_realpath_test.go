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
