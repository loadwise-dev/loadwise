package tsconfig

import (
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// askedFS answers every read and remembers the spelling it was asked for.
type askedFS struct {
	vfs.FS
	asked []string
}

func (shared *askedFS) ReadFile(path string) (string, bool) {
	shared.asked = append(shared.asked, path)
	return "{}", true
}

// The engine reads the same files by their `/` spelling, so another spelling would read them from the disk again.
func TestTheSharedFileSystemIsAskedBySlashSpelling(t *testing.T) {
	directory := t.TempDir()
	shared := &askedFS{}
	name := filepath.Join(directory, "tsconfig.json")
	if _, ok := OSHostSharingFS(directory, files.NewWorkingTree().Directories(), shared).ReadFile(name); !ok {
		t.Fatal("the shared file was not read")
	}
	if len(shared.asked) != 1 || shared.asked[0] != filepath.ToSlash(name) {
		t.Fatalf("asked for %q, want %q", shared.asked, filepath.ToSlash(name))
	}
}
