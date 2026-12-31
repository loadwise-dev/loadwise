package system_test

import (
	"errors"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// sizedFS reports one size for every file and counts the reads.
type sizedFS struct {
	vfs.FS
	size  int64
	reads int
}

type sizedInfo struct {
	vfs.FileInfo
	size int64
}

func (info sizedInfo) Size() int64 { return info.size }

func (files *sizedFS) Stat(path string) vfs.FileInfo {
	return sizedInfo{files.FS.Stat(path), files.size}
}

func (files *sizedFS) ReadFile(path string) (string, bool) {
	files.reads++
	return files.FS.ReadFile(path)
}

// A page of several gigabytes, such as a saved report, must be refused by its size, not after filling the memory.
func TestAFileNoCompactReaderAcceptsIsNotRead(t *testing.T) {
	disk := vfstest.FromMap(map[string]string{"/project/report.html": "<p></p>"}, true)
	huge := &sizedFS{FS: disk, size: 5 << 30}

	_, err := system.ReadHTMLSource(huge, "/project/report.html")

	var tooLarge *system.RangeError
	if !errors.As(err, &tooLarge) || tooLarge.Message != "HTML source exceeds the 1 MiB size limit" {
		t.Errorf("error %v", err)
	}
	if huge.reads != 0 {
		t.Errorf("the file was read %d times", huge.reads)
	}
}
