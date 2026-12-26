//go:build !windows

package checkrun

import (
	"errors"
	"os"
	"syscall"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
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

// trustedAncestor is one folder on the way to a cache folder: owned by the user (or root, above the cache's own
// folders), not writable by others unless sticky, and a private cache directory. A link is trusted only when root
// owns it above the cache's own folders.
func trustedAncestor(info os.FileInfo, cacheOwned, isCacheDirectory bool) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	uid := uint32(os.Getuid())
	if !info.IsDir() {
		return info.Mode()&os.ModeSymlink != 0 && stat.Uid == 0 && !cacheOwned
	}
	if stat.Uid != uid && (cacheOwned || stat.Uid != 0) {
		return false
	}
	mode := uint32(stat.Mode)
	if mode&0o022 != 0 && (cacheOwned || mode&0o1000 == 0) {
		return false
	}
	return !isCacheDirectory || mode&0o077 == 0
}
