package system

import (
	"errors"
	"io/fs"
	"path/filepath"
	"reflect"
	"testing"
	"testing/fstest"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// The OS can allow stat on a directory but deny listing its contents.
type deniedListingFS struct {
	vfs.FS
	blocked string
	failure error
	program rule.Program
}

func (fileSystem *deniedListingFS) LoadwiseProgram() *rule.Program { return &fileSystem.program }

func (fileSystem *deniedListingFS) GetAccessibleEntries(directory string) vfs.Entries {
	if directory == fileSystem.blocked {
		return vfs.Entries{}
	}
	return fileSystem.FS.GetAccessibleEntries(directory)
}

func (fileSystem *deniedListingFS) WalkDir(directory string, walk vfs.WalkDirFunc) error {
	if directory == fileSystem.blocked {
		return walk(directory, nil, fileSystem.failure)
	}
	return fileSystem.FS.WalkDir(directory, walk)
}

func TestListFilesUnreadableDirectory(t *testing.T) {
	root := testRoot + "/project"
	blocked := root + "/blocked"
	fileSystem := &deniedListingFS{
		FS: vfstest.FromMap(map[string]any{
			blocked + "/one.ts":      "export const hidden = 1",
			root + "/empty":          &fstest.MapFile{Mode: fs.ModeDir},
			root + "/visible/two.ts": "export const visible = 2",
		}, true),
		blocked: blocked,
	}
	for code, failure := range map[string]error{
		"EACCES": fs.ErrPermission,
		"EPERM":  newNodeError("EPERM", "scandir", blocked),
	} {
		fileSystem.failure = failure
		var skippedFiles []model.SkippedFile
		coverage := &InventoryCoverage{SkippedFiles: &skippedFiles}
		files, err := ListFilesWithoutGit(fileSystem, root, InventoryOptions{Coverage: coverage})
		if err != nil || !reflect.DeepEqual(files, []string{"visible/two.ts"}) {
			t.Fatalf("%s inventory = %v, %v", code, files, err)
		}
		reason := "Could not list directory (" + code + ")"
		want := model.SkippedFile{File: filepath.FromSlash(blocked), Reason: reason}
		if !reflect.DeepEqual(skippedFiles, []model.SkippedFile{want}) {
			t.Errorf("skips = %v, want %v", skippedFiles, want)
		}
		note := "Note: " + reason + ": " + jskit.JSONStringify(want.File)
		if notes := fileSystem.program.TakeNotes(); !reflect.DeepEqual(notes, []string{note}) {
			t.Errorf("notes = %v, want %s", notes, note)
		}
	}
	fileSystem.failure = errors.New("unexpected listing failure")
	if _, err := ListFilesWithoutGit(fileSystem, root, InventoryOptions{}); !errors.Is(err, fileSystem.failure) {
		t.Errorf("unexpected listing failure was lost: %v", err)
	}
	fileSystem.blocked = root
	fileSystem.failure = fs.ErrPermission
	if _, err := ListFilesWithoutGit(fileSystem, root, InventoryOptions{}); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("unreadable root must fail the scan: %v", err)
	}
}
