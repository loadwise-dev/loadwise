//go:build !windows

package fixwrite

import (
	"os"
	"syscall"
)

// hardLinkCount is `stat.nlink`.
func hardLinkCount(_ string, info os.FileInfo) uint64 {
	status, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 1
	}
	return uint64(status.Nlink)
}
