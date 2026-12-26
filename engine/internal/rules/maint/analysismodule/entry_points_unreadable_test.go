package analysismodule

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestEntryPointSearchNamesTheFolderItCouldNotList(t *testing.T) {
	disk := vfstest.FromMap(map[string]string{"/repo/closed/a.ts": ""}, true)
	program := &rule.Program{Scan: &rule.Scan{CurrentDirectory: "/repo"}}
	program.FS = testprogram.UnreadableFS{FS: disk, Program: program, Paths: []string{"/repo/closed"}}

	sourceFilesBelow(program.FS, "/repo")
	// A folder that does not exist is expected and stays silent.
	sourceFilesBelow(program.FS, "/repo/missing")

	want := []string{"Note: could not read " + filepath.FromSlash("/repo/closed") + " (EACCES); skipped it when looking for entry points."}
	if notes := program.TakeNotes(); !slices.Equal(notes, want) {
		t.Errorf("notes %q, want %q", notes, want)
	}
}
