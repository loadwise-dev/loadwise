//go:build !windows

package system

import (
	"os"
	"syscall"
)

// deviceOf is `stat.dev`; ok is false where the platform does not report it.
func deviceOf(info os.FileInfo) (uint64, bool) {
	status, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(status.Dev), true
}
