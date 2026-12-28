package system_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// The skip note names why the read failed, not that the file is absent.
func TestBoundedReadNamesTheFailureOfTheRead(t *testing.T) {
	disk := vfstest.FromMap(map[string]string{"/project/locked.ts": "export {};"}, true)
	refused := testprogram.UnreadableFS{FS: disk, Paths: []string{"/project/locked.ts"}}

	_, err := system.ReadBoundedSourceBytes(refused, "/project/locked.ts", "Standalone", nil)

	if code := system.ErrorCode(err); code != "EPERM" {
		t.Errorf("code %q (%v)", code, err)
	}
}
