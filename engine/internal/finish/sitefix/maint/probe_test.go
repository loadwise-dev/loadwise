package maint

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// listedFS counts the folders it lists.
type listedFS struct {
	vfs.FS
	listed int
}

func (files *listedFS) GetAccessibleEntries(path string) vfs.Entries {
	files.listed++
	return files.FS.GetAccessibleEntries(path)
}

// Expanding the workspace patterns lists every folder they can name, so it happens once in a run and not per file.
func TestTestPathsShareTheDeclaredWorkspaces(t *testing.T) {
	disk := &listedFS{FS: vfstest.FromMap(map[string]string{
		"/repo/package.json":                     `{"workspaces":["packages/*"]}`,
		"/repo/packages/test-utils/package.json": `{}`,
		"/repo/packages/test-utils/index.ts":     "",
		"/repo/packages/test-utils/other.ts":     "",
	}, true)}
	run := newRun(nil, Options{FS: disk})
	if !run.testPath("/repo/packages/test-utils/index.ts", "") || disk.listed == 0 {
		t.Fatal("a helper workspace holds test files")
	}
	disk.listed = 0
	if !run.testPath("/repo/packages/test-utils/other.ts", "") || disk.listed != 0 {
		t.Fatalf("listed %d folders again", disk.listed)
	}
}
