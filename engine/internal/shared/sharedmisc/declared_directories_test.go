package sharedmisc

import (
	"io/fs"
	"os"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// listedFS counts the folders it lists and cannot list the one named locked.
type listedFS struct {
	vfs.FS
	listed int
	locked string
}

func (files *listedFS) GetAccessibleEntries(path string) vfs.Entries {
	files.listed++
	if path == files.locked {
		return vfs.Entries{}
	}
	return files.FS.GetAccessibleEntries(path)
}

func (files *listedFS) WalkDir(root string, walk vfs.WalkDirFunc) error {
	if root == files.locked {
		return walk(root, nil, &fs.PathError{Op: "open", Path: root, Err: os.ErrPermission})
	}
	return files.FS.WalkDir(root, walk)
}

// scanJobFS is a job's file system that also names its scan, as the engine's does.
type scanJobFS struct{ executionJobFS }

func (files *scanJobFS) LoadwiseScan() *rule.Scan { return files.program.Scan }

// classifyInTwoPrograms asks two programs of one scan about a file of a declared helper workspace and returns the
// notes of each and the folders the second one listed.
func classifyInTwoPrograms(t *testing.T, disk *listedFS, shares bool) (notes [2][]string, listedAgain int) {
	t.Helper()
	scan := &rule.Scan{CurrentDirectory: "/repo", SharesDiskAnswers: shares}
	for index := range notes {
		disk.listed = 0
		files := &scanJobFS{executionJobFS{FS: disk}}
		files.program = &rule.Program{Scan: scan, FS: files, Index: index}
		if kind := TestPathKindInProject(files, "/repo/packages/test-utils/index.ts", nil); kind != TestPathHelper {
			t.Fatalf("program %d: kind %q, want %q", index, kind, TestPathHelper)
		}
		notes[index] = files.program.TakeNotes()
	}
	return notes, disk.listed
}

func helperWorkspace(locked string) *listedFS {
	return &listedFS{locked: locked, FS: vfstest.FromMap(map[string]string{
		"/repo/package.json":                     `{"workspaces":["packages/*","locked/*"]}`,
		"/repo/packages/test-utils/package.json": `{}`,
		"/repo/packages/test-utils/index.ts":     "",
		"/repo/locked/file.txt":                  "",
	}, true)}
}

func TestProgramsShareTheDeclaredWorkspacesUnlessEachIsStored(t *testing.T) {
	if _, listed := classifyInTwoPrograms(t, helperWorkspace(""), true); listed != 0 {
		t.Errorf("the second program listed %d folders again", listed)
	}
	// Each stored outcome needs its own record of what it depends on.
	if _, listed := classifyInTwoPrograms(t, helperWorkspace(""), false); listed == 0 {
		t.Error("the second program listed no folder, so its outcome would not depend on them")
	}
}

func TestEveryProgramNotesAnUnreadableWorkspaceFolder(t *testing.T) {
	notes, _ := classifyInTwoPrograms(t, helperWorkspace("/repo/locked"), true)
	if len(notes[0]) != 1 || !slices.Equal(notes[0], notes[1]) {
		t.Errorf("notes %q and %q", notes[0], notes[1])
	}
}

func TestSharedTestPathRootsKeepWorkspaceReadFailuresLocal(t *testing.T) {
	disk := helperWorkspace("/repo/locked")
	scan := &rule.Scan{CurrentDirectory: "/repo", SharesDiskAnswers: true}
	var roots TestPathRoots
	for i, file := range []string{"index.ts", "other.ts"} {
		worker := &scanJobFS{executionJobFS{FS: disk}}
		worker.program = &rule.Program{Scan: scan, FS: worker, Index: i}
		if got := roots.Kind(worker, "/repo/packages/test-utils/"+file, file); got != TestPathHelper {
			t.Errorf("worker %d got %q", i, got)
		}
		if notes := worker.program.TakeNotes(); len(notes) != 1 {
			t.Errorf("worker %d should see its own listing failure, got %q", i, notes)
		}
	}
}
