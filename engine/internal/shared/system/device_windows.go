//go:build windows

package system

import "os"

// deviceOf is `stat.dev`. Windows keeps the volume serial number behind a file handle, which the virtual file system
// does not open, so no device is reported and the same-device check is skipped.
func deviceOf(_ os.FileInfo) (uint64, bool) {
	return 0, false
}
