package plan

import (
	"io/fs"
	"path/filepath"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

type deniedDirectoryFS struct{ vfs.FS }

func (deniedDirectoryFS) DirectoryExists(string) bool             { return true }
func (deniedDirectoryFS) GetAccessibleEntries(string) vfs.Entries { return vfs.Entries{} }
func (deniedDirectoryFS) WalkDir(string, vfs.WalkDirFunc) error   { return fs.ErrPermission }

func TestUnreadableSourceSweepWithoutConfig(t *testing.T) {
	root := t.TempDir()
	notes := []string{}
	run := &sourceRun{
		cwd: root, notes: &notes, noteKeys: map[string]bool{}, skipped: &coveragenotes.SkippedFiles{},
		check:      &lwconfig.CheckOptions{Settings: &lwconfig.Settings{}},
		fileSystem: deniedDirectoryFS{}, source: &workspace.Source{}, host: tsconfig.OSHost(root),
	}
	run.carrier = run.newCarrier()
	system.ReadChildDirectory(run.carrier, filepath.Join(root, "denied"), nil)
	run.recordDirectorySkips()
	if len(run.skipped.Entries) != 1 || run.skipped.Entries[0].File != "denied" {
		t.Fatalf("skipped = %v", run.skipped.Entries)
	}
}

type failedDirectoryHost struct {
	tsconfig.Host
	failures map[string]error
}

func (host failedDirectoryHost) SourceDirectoryFailures() map[string]error { return host.failures }

func TestUnreadableSourceDirectoryScope(t *testing.T) {
	root := t.TempDir()
	notes := []string{}
	run := &sourceRun{
		cwd: root, notes: &notes, noteKeys: map[string]bool{}, skipped: &coveragenotes.SkippedFiles{},
		check:  &lwconfig.CheckOptions{Settings: &lwconfig.Settings{}},
		source: &workspace.Source{Entries: []workspace.ScanEntry{{Scope: filepath.Join(root, "src")}}},
		host: failedDirectoryHost{failures: map[string]error{
			filepath.Join(root, "src", "z"): fs.ErrPermission,
			filepath.Join(root, "src", "a"): fs.ErrPermission,
			filepath.Join(root, "other"):    fs.ErrPermission,
		}},
	}
	run.source.NamedFiles = []string{"main.ts"}
	run.carrier = run.newCarrier()
	run.recordDirectorySkips()
	if len(notes) != 0 {
		t.Fatalf("unrelated directory reported in named scan: %v", notes)
	}
	run.source.NamedFiles = nil
	run.recordDirectorySkips()
	run.recordDirectorySkips()
	want := []model.SkippedFile{
		{File: "src/a", Reason: "Could not list directory (EACCES)"},
		{File: "src/z", Reason: "Could not list directory (EACCES)"},
	}
	if !slices.Equal(run.skipped.Entries, want) || len(notes) != len(want) {
		t.Fatalf("skipped = %v, notes = %v", run.skipped.Entries, notes)
	}
}
