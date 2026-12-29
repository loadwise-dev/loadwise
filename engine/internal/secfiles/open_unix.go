//go:build !windows

package secfiles

import (
	"errors"
	"os"
	"syscall"
)

var errNotRegular = errors.New("secfiles: not a regular file")

func openNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

func isNoFollowError(err error) bool {
	return errors.Is(err, syscall.ELOOP) || errors.Is(err, errNotRegular)
}
