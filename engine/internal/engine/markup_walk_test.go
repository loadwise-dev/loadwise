package engine

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

func TestWalkDirUsesTheInventoryReads(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "one.html"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	directories := files.NewDirectories()
	directories.Read(root)
	if err := os.WriteFile(filepath.Join(root, "two.html"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	walked := func(session *Session) []string {
		names := []string{}
		if err := session.FS().WalkDir(tspath.NormalizeSlashes(root), func(_ string, entry vfs.DirEntry, err error) error {
			if err == nil && !entry.IsDir() {
				names = append(names, entry.Name())
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return names
	}
	alone, sharing := NewSession(), NewSession()
	sharing.ShareDirectories(directories)
	if names := walked(sharing); !slices.Equal(names, []string{"one.html"}) {
		t.Errorf("the walk did not use the inventory's reads: %v", names)
	}
	if names := walked(alone); !slices.Equal(names, []string{"one.html", "two.html"}) {
		t.Errorf("a session without an inventory walks the disk: %v", names)
	}
}
