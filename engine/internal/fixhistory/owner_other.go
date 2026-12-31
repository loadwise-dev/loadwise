//go:build !windows

package fixhistory

import (
	"errors"
	"io/fs"
	"os"
	"syscall"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

func ownedBy(info fs.FileInfo, closedBits uint32) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Getuid()) && uint32(stat.Mode)&closedBits == 0
}

// ownedAndClosed: the user's own, closed to other accounts.
func ownedAndClosed(info fs.FileInfo) bool { return ownedBy(info, 0o077) }

// ownedStateBase: the user's own, closed to others' writes.
func ownedStateBase(info fs.FileInfo) bool { return ownedBy(info, 0o022) }

// LinkCount is fs.statSync(path).nlink.
func LinkCount(path string) (uint64, error) {
	info, err := observed.Stat(path)
	if err != nil {
		return 0, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, errors.New("no link count")
	}
	return uint64(stat.Nlink), nil
}
