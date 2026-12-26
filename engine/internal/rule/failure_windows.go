//go:build windows

package rule

import "syscall"

// errnoFailureCode maps a Win32 error the way libuv's uv_translate_sys_error does, which is where Node's codes come
// from on Windows.
func errnoFailureCode(errno syscall.Errno) string {
	switch errno {
	case syscall.ERROR_FILE_NOT_FOUND, syscall.ERROR_PATH_NOT_FOUND, 123, 161: // ERROR_INVALID_NAME, ERROR_BAD_PATHNAME
		return FailureNoEntry
	case 267: // ERROR_DIRECTORY
		return FailureNotDirectory
	case 1: // ERROR_INVALID_FUNCTION: what reading a directory gives; Node reports EISDIR
		return FailureIsDirectory
	case syscall.ERROR_ACCESS_DENIED, 1314: // ERROR_PRIVILEGE_NOT_HELD
		return FailureNotPermitted
	case 998, 740, 1920: // ERROR_NOACCESS, ERROR_ELEVATION_REQUIRED, ERROR_CANT_ACCESS_FILE
		return FailureAccessDenied
	case 32, 33, 170: // ERROR_SHARING_VIOLATION, ERROR_LOCK_VIOLATION, ERROR_BUSY
		return FailureBusy
	case 1921: // ERROR_CANT_RESOLVE_FILENAME
		return FailureSymlinkLoop
	}
	return ""
}
