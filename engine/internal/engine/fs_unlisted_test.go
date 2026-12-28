package engine

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// unlistedFS holds one folder that can be entered but not listed.
type unlistedFS struct {
	vfs.FS
	folder string
}

func (fileSystem unlistedFS) GetAccessibleEntries(path string) vfs.Entries {
	if path == fileSystem.folder {
		return vfs.Entries{}
	}
	return fileSystem.FS.GetAccessibleEntries(path)
}

func TestProjectBelowAFolderThatCannotBeListed(t *testing.T) {
	files := map[string]string{"/shared/project/index.ts": "export {}", "/shared/notes.txt": "text"}
	fileSystem := newScanFS(unlistedFS{FS: vfstest.FromMap(files, true), folder: "/shared"})
	for _, folder := range []string{"/shared", "/shared/project"} {
		if !fileSystem.DirectoryExists(folder) {
			t.Errorf("%s is there but was reported missing", folder)
		}
	}
	if !fileSystem.FileExists("/shared/notes.txt") || !fileSystem.FileExists("/shared/project/index.ts") {
		t.Error("a file below the unlisted folder was reported missing")
	}
	for _, missing := range []string{"/shared/other", "/shared/project/other", "/shared/notes.txt"} {
		if fileSystem.DirectoryExists(missing) {
			t.Errorf("%s was reported as a folder", missing)
		}
	}
	if fileSystem.FileExists("/shared/project") || fileSystem.FileExists("/shared/absent.txt") {
		t.Error("a folder or a missing path was reported as a file")
	}
}
