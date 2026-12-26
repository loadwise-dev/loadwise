//go:build !windows

package files

import (
	"errors"
	"io/fs"
	"slices"
	"strings"
	"syscall"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

func direntKind(entry fs.DirEntry) kind {
	return modeKind(entry.Type())
}

// libuv's scandir sorts names with strcmp.
func sortListing(listing []dirent) {
	slices.SortFunc(listing, func(left, right dirent) int { return strings.Compare(left.name, right.name) })
}

func lstatKind(path string) (kind, error) {
	info, err := observed.Lstat(path)
	if err != nil {
		if missing(err) {
			return kindMissing, nil
		}
		return kindMissing, newNodeError(err, "lstat", path)
	}
	return modeKind(info.Mode()), nil
}

func errorCode(err error) string {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		if errors.Is(err, fs.ErrNotExist) {
			return "ENOENT"
		}
		return ""
	}
	switch errno {
	case syscall.ENOENT:
		return "ENOENT"
	case syscall.ENOTDIR:
		return "ENOTDIR"
	case syscall.EACCES:
		return "EACCES"
	case syscall.EPERM:
		return "EPERM"
	case syscall.ELOOP:
		return "ELOOP"
	case syscall.EBUSY:
		return "EBUSY"
	case syscall.ENAMETOOLONG:
		return "ENAMETOOLONG"
	}
	return "UNKNOWN"
}

func realpathNative(path string) (string, error) {
	return observed.EvalSymlinks(path)
}

func deviceOf(path string) (uint64, error) {
	info, err := observed.Stat(path)
	if err != nil {
		return 0, err
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(stat.Dev), nil
	}
	return 0, nil
}

func fileKey(path string) string {
	return path
}
