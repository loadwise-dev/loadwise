package corerules

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// brokenFS panics on every read, on purpose: recovering from a nil pointer ends the process on some Windows machines
// (golang/go#81238).
type brokenFS struct{ vfs.FS }

func (brokenFS) Stat(string) vfs.FileInfo       { panic("injected") }
func (brokenFS) FileExists(string) bool         { panic("injected") }
func (brokenFS) ReadFile(string) (string, bool) { panic("injected") }

// A panic that stayed on a reading goroutine would end the process with every report.
func TestAPanicOfAModuleReaderReachesTheRule(t *testing.T) {
	files := []string{"/app/a.js", "/app/b.js", "/app/c.js"}
	for name, read := range map[string]func(){
		"page modules": func() { readLevel(brokenFS{}, files, "/app", "/app/package.json") },
		"package code": func() { readPackageCode(brokenFS{}, files) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("the failure of a reader was lost")
				}
			}()
			read()
		})
	}
}
