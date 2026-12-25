//go:build !windows

package system

import (
	"errors"
	"syscall"
)

// workingDirectoryTooLong reports whether a program did not start only because the path of its folder is too long.
func workingDirectoryTooLong(err error, _ string) bool { return errors.Is(err, syscall.ENAMETOOLONG) }
