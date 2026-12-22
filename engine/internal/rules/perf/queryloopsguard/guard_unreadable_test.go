package queryloopsguard

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestGuardRegistrationDiscoveryNamesWhatItCouldNotRead(t *testing.T) {
	disk := vfstest.FromMap(map[string]string{"/project/locked.ts": "", "/project/closed/a.ts": ""}, true)
	program := &rule.Program{Scan: &rule.Scan{CurrentDirectory: "/project"}}
	fileSystem := testprogram.UnreadableFS{FS: disk, Program: program, Paths: []string{"/project/locked.ts", "/project/closed"}}
	program.FS = fileSystem

	scanProject("/project", &rule.Context{Scan: program.Scan, Program: program})

	const consequence = "); guards registered there were not seen."
	want := []string{
		"Note: could not read " + filepath.FromSlash("/project/locked.ts") + " (EPERM" + consequence,
		"Note: could not read " + filepath.FromSlash("/project/closed") + " (EACCES" + consequence,
	}
	if notes := program.TakeNotes(); !slices.Equal(notes, want) {
		t.Errorf("notes %q, want %q", notes, want)
	}
}
