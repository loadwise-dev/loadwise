package maint

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

type strictPosixFS struct {
	mutex     sync.Mutex
	statCalls []string
}

func (f *strictPosixFS) UseCaseSensitiveFileNames() bool            { return false }
func (f *strictPosixFS) FileExists(string) bool                     { return false }
func (f *strictPosixFS) ReadFile(string) (string, bool)             { return "", false }
func (f *strictPosixFS) WriteFile(string, string) error             { return vfs.ErrPermission }
func (f *strictPosixFS) AppendFile(string, string) error            { return vfs.ErrPermission }
func (f *strictPosixFS) Remove(string) error                        { return vfs.ErrPermission }
func (f *strictPosixFS) Chtimes(string, time.Time, time.Time) error { return vfs.ErrPermission }
func (f *strictPosixFS) DirectoryExists(string) bool                { return false }
func (f *strictPosixFS) GetAccessibleEntries(string) vfs.Entries    { return vfs.Entries{} }
func (f *strictPosixFS) WalkDir(string, vfs.WalkDirFunc) error      { return nil }
func (f *strictPosixFS) Realpath(path string) string                { return path }
func (f *strictPosixFS) Stat(path string) vfs.FileInfo {
	if strings.ContainsRune(path, '\\') || !tspath.IsRootedDiskPath(path) {
		panic("vfs: path is not normalized absolute POSIX: " + path)
	}
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.statCalls = append(f.statCalls, path)
	return nil
}

type stubProject struct{ root string }

func (p stubProject) Root() string                                 { return p.root }
func (p stubProject) ReadFile(string) (string, bool)               { return "", false }
func (p stubProject) ReadDir(string) ([]string, bool)              { return nil, false }
func (p stubProject) CompilerOptions(string) *core.CompilerOptions { return nil }
func (p stubProject) ListFiles() ([]string, bool)                  { return nil, false }

type stubLoader struct{}

func (stubLoader) Load(string) *sitefix.File { return nil }

func TestAttachPortedNormalizesWindowsPathsBeforeStat(t *testing.T) {
	fs := &strictPosixFS{}
	win := nodepath.Win32
	first := jsv.NewObject()
	first.Set("ruleId", "var-declaration")
	first.Set("file", "src/a.ts")
	first.Set("line", 1)
	first.Set("column", 1)
	second := jsv.NewObject()
	second.Set("ruleId", "var-declaration")
	second.Set("file", "src/b.ts")
	second.Set("line", 1)
	second.Set("column", 1)
	findings := []*jsv.Object{first, second}
	AttachPorted(findings, stubLoader{}, Options{
		FS:      fs,
		Paths:   &win,
		Project: stubProject{root: `C:\repo\project`},
	})
	if len(fs.statCalls) != 2 {
		t.Fatalf("expected 2 Stat calls, got %d (%v)", len(fs.statCalls), fs.statCalls)
	}
	// Workers ask in any order.
	slices.Sort(fs.statCalls)
	if fs.statCalls[0] != "C:/repo/project/src/a.ts" || fs.statCalls[1] != "C:/repo/project/src/b.ts" {
		t.Fatalf("unexpected Stat paths: %v", fs.statCalls)
	}
}
