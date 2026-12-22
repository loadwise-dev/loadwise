//go:build !windows

package checkrun

import (
	"errors"
	"os"
	"syscall"
)

// userStateDirectory is storageAt's check of the state base: the user's own, closed to others' writes.
func userStateDirectory(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Getuid()) && uint32(stat.Mode)&0o022 == 0
}

// privateDirectory is isPrivateDirectory of notify-editor.ts: owned by the user and closed to others.
func privateDirectory(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Getuid()) && uint32(stat.Mode)&0o077 == 0
}

// linkCount is fs.statSync(path).nlink.
func linkCount(path string) (uint64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, errors.New("no link count")
	}
	return uint64(stat.Nlink), nil
}

// trustedReportDirectory is reportBase's check: the user's or root's, and if others can write to it, sticky.
func trustedReportDirectory(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	trustedOwner := stat.Uid == uint32(os.Getuid()) || stat.Uid == 0
	mode := uint32(stat.Mode)
	return trustedOwner && (mode&0o022 == 0 || mode&0o1000 != 0)
}
