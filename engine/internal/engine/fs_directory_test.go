package engine

import (
	"os"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestRootListingKeepsItsSeparator(t *testing.T) {
	for _, root := range []string{"/", "C:/"} {
		shared := newScanFS(vfstest.FromMap(map[string]string{root + "index.ts": "export {}"}, true))
		shared.watch = &inputWatch{}
		job := newJobFS(shared, nil)
		listing := job.GetAccessibleEntries(root)
		if len(listing.Files) != 1 || listing.Files[0] != "index.ts" {
			t.Fatalf("listing %q returned %v", root, listing)
		}
		if recorded := job.inputs().Listings; len(recorded) != 1 || recorded[0][0] != root {
			t.Errorf("cached listing for %q = %v", root, recorded)
		}
		if observed := shared.watch.snapshot().Listings; len(observed) != 1 || observed[0] != root {
			t.Errorf("watched listing for %q = %v", root, observed)
		}
	}
}

func TestCaseInsensitiveListingsUseCompilerSpelling(t *testing.T) {
	disk := vfstest.FromMap(map[string]string{
		"/repo/İtem.ts":       "export {}",
		"/repo/İtem/index.ts": "export {}",
	}, false)
	shared := newScanFS(disk)
	for _, stem := range []string{"/repo/İtem", "/repo/İTEM", "/repo/item"} {
		if shared.FileExists(stem+".ts") != disk.FileExists(stem+".ts") || shared.DirectoryExists(stem) != disk.DirectoryExists(stem) {
			t.Errorf("cached file or directory probe disagrees with the compiler for %q", stem)
		}
	}
}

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

func TestListingDoesNotRuleOutAlternateSpellings(t *testing.T) {
	// A Windows short name works in direct probes but does not appear in the listing.
	disk := vfstest.FromMap(map[string]string{
		"/repo/SOURCE~1.TS":       "export {}",
		"/repo/MODULE~1/index.ts": "export {}",
	}, false)
	shared := newScanFS(disk)
	shared.listed = vfstest.FromMap(map[string]string{
		"/repo/source-file.ts":         "export {}",
		"/repo/module-folder/index.ts": "export {}",
	}, false)
	if !shared.FileExists("/repo/SOURCE~1.TS") || !shared.DirectoryExists("/repo/MODULE~1") {
		t.Fatal("a cached listing hid a valid short name")
	}
	if shared.FileExists("/repo/MISSING~1.TS") || shared.DirectoryExists("/repo/MISSING~1") {
		t.Fatal("an absent short name was reported as present")
	}
}

func TestHasOneSpelling(t *testing.T) {
	for name, want := range map[string]bool{"node_modules": true, ".git": true, "PROGRA~1": false, "folder.": false, "folder ": false, "caf\u00e9": false} {
		if got := hasOneSpelling(name); got != want {
			t.Errorf("hasOneSpelling(%q) = %v", name, got)
		}
	}
}

func TestMissingModuleTreeUsesKnownAncestor(t *testing.T) {
	root := tspath.NormalizeSlashes(t.TempDir())
	if err := os.WriteFile(root+"/index.ts", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fileSystem := newDiskScanFS()
	questions := &directoryQuestions{FS: fileSystem.listed, asked: map[string]int{}}
	fileSystem.listed = questions
	job := newJobFS(fileSystem, nil)
	if !job.FileExists(root + "/index.ts") {
		t.Fatal("missing source file")
	}
	// A nested package may be probed before or after the node_modules listing itself.
	for _, suffix := range []string{"/@types/a", "/b", "/@scope/c/subpath"} {
		path := root + "/node_modules" + suffix
		if job.DirectoryExists(path) || job.FileExists(path+"/package.json") {
			t.Errorf("unexpected package at %s", path)
		}
		if _, recorded := job.probed[path]; !recorded {
			t.Errorf("package probe missing from job inputs at %s", path)
		}
	}
	if len(questions.asked) != 1 || questions.asked[root] != 1 {
		t.Errorf("asked about %v, want only %s", questions.asked, root)
	}
}

func TestExistingModuleTreeStillProbesUnknownDescendant(t *testing.T) {
	root := tspath.NormalizeSlashes(t.TempDir())
	scope := root + "/node_modules/@example"
	if err := os.MkdirAll(scope+"/pkg", 0o700); err != nil {
		t.Fatal(err)
	}
	fileSystem := newDiskScanFS()
	fileSystem.GetAccessibleEntries(root)
	if !fileSystem.DirectoryExists(scope + "/pkg") {
		t.Fatal("lost nested package under a listed ancestor")
	}
	if fileSystem.DirectoryExists(scope + "/missing/child") {
		t.Fatal("a known ancestor cannot establish a descendant exists")
	}
}
