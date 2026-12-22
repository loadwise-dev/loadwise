//go:build !windows

package replay

import (
	"errors"
	"os"
	"syscall"
)

// errUntrusted is an entry file that another user could have written or that has a second name.
var errUntrusted = errors.New("replay: the stored result is not a private file")

// ownPrivateFile reports whether info is a regular file with one name that the user owns and no one else can read
// or write.
func ownPrivateFile(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && info.Mode().IsRegular() && stat.Nlink == 1 && stat.Uid == uint32(os.Getuid()) && info.Mode().Perm()&0o077 == 0
}

// openTrusted opens an entry file for reading without following a link, and only if the opened file is the private
// file its name showed: a file swapped in between is refused.
func openTrusted(path string) (*os.File, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !ownPrivateFile(before) {
		return nil, errUntrusted
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	opened, err := file.Stat()
	if err != nil || !os.SameFile(before, opened) || !ownPrivateFile(opened) {
		file.Close()
		return nil, errUntrusted
	}
	return file, nil
}
