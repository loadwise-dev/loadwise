//go:build !windows

package rule

import "syscall"

// errnoFailureCode names the POSIX errors Node reports under their own names.
func errnoFailureCode(errno syscall.Errno) string {
	switch errno {
	case syscall.ENOENT:
		return FailureNoEntry
	case syscall.ENOTDIR:
		return FailureNotDirectory
	case syscall.EACCES:
		return FailureAccessDenied
	case syscall.EPERM:
		return FailureNotPermitted
	case syscall.EBUSY:
		return FailureBusy
	case syscall.ELOOP:
		return FailureSymlinkLoop
	case syscall.EISDIR:
		return FailureIsDirectory
	}
	return ""
}
