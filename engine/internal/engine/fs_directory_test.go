package engine

import (
	"os"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// directoryQuestions counts what the disk is asked about folders.
type directoryQuestions struct {
	vfs.FS
	asked map[string]int
}

func (questions *directoryQuestions) DirectoryExists(path string) bool {
	questions.asked[path]++
	return questions.FS.DirectoryExists(path)
}

func TestListingAFolderUsesTheListingOfItsParent(t *testing.T) {
	root := tspath.NormalizeSlashes(t.TempDir())
	if err := os.MkdirAll(root+"/source/inner", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root+"/source/inner/file.ts", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fileSystem := newDiskScanFS()
	questions := &directoryQuestions{FS: fileSystem.listed, asked: map[string]int{}}
	fileSystem.listed = questions
	if !fileSystem.FileExists(root + "/source/inner/file.ts") {
		t.Fatal("a folder whose parent is not listed yet was not found")
	}
	if !fileSystem.DirectoryExists(root+"/source") || fileSystem.FileExists(root+"/missing/file.ts") || fileSystem.FileExists(root+"/miss~1/file.ts") {
		t.Fatal("wrong answers beside a listed folder")
	}
	if !fileSystem.DirectoryExists(root + "/source/inner") {
		t.Fatal("a listed folder was not found")
	}
	want := map[string]int{root + "/source/inner": 1, root: 1, root + "/miss~1": 1}
	for path, count := range want {
		if questions.asked[path] != count {
			t.Errorf("asked %d times about %s, want %d", questions.asked[path], path, count)
		}
	}
	if len(questions.asked) != len(want) {
		t.Errorf("asked about %v", questions.asked)
	}
}

func TestHasOneSpelling(t *testing.T) {
	for name, want := range map[string]bool{"node_modules": true, ".git": true, "PROGRA~1": false, "folder.": false, "folder ": false, "caf\u00e9": false} {
		if got := hasOneSpelling(name); got != want {
			t.Errorf("hasOneSpelling(%q) = %v", name, got)
		}
	}
}
