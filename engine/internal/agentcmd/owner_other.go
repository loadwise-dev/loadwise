//go:build !windows

package agentcmd

import (
	"io/fs"
	"os"
	"syscall"
)

// ownedAndClosed: the user's own, closed to other accounts.
func ownedAndClosed(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Getuid()) && uint32(stat.Mode)&0o077 == 0
}
