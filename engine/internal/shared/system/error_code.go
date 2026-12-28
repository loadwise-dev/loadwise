// Port of lib/shared/system/error-code.ts.
package system

import (
	"errors"
	"io/fs"
	"runtime"
	"syscall"
)

// What a caught value says, without assuming it is an Error: `catch` variables are `unknown`.

// Windows errors that libuv translates to a Node.js code other than the one Go's error predicates give.
const (
	// windowsAccessDenied is ERROR_ACCESS_DENIED, which Node reports as EPERM (EACCES is ERROR_NOACCESS).
	windowsAccessDenied syscall.Errno = 5
	// windowsSharingViolation is ERROR_SHARING_VIOLATION, which Node reports as EBUSY.
	windowsSharingViolation syscall.Errno = 32
	// windowsLockViolation is ERROR_LOCK_VIOLATION, which Node reports as EBUSY.
	windowsLockViolation syscall.Errno = 33
)

// codedError is an error that already carries its Node.js system error code.
type codedError interface {
	Code() string
}

// nodeError is an error made here for a failure Node reports with a code: its message reads like Node's, `ENOENT: no
// such file or directory, open 'file'`.
type nodeError struct {
	code    string
	message string
}

func (err *nodeError) Error() string {
	return err.message
}

// Code is the Node.js system error code.
func (err *nodeError) Code() string {
	return err.code
}

var nodeErrorDescriptions = map[string]string{
	"ENOENT":  "no such file or directory",
	"ENOTDIR": "not a directory",
	"EISDIR":  "illegal operation on a directory",
	"EACCES":  "permission denied",
}

// newNodeError is the error `fs.<syscall>Sync(path)` throws with `code`.
func newNodeError(code string, syscallName string, path string) error {
	return &nodeError{code: code, message: code + ": " + nodeErrorDescriptions[code] + ", " + syscallName + " '" + path + "'"}
}

// ErrorCode is the Node.js system error code (`ENOENT`, `EEXIST`, ...) of a caught value, if it carries one. The
// empty string is `undefined`.
func ErrorCode(err error) string {
	if err == nil {
		return ""
	}
	var coded codedError
	if errors.As(err, &coded) {
		return coded.Code()
	}
	var windowsErrno syscall.Errno
	if runtime.GOOS == "windows" && errors.As(err, &windowsErrno) {
		switch windowsErrno {
		case windowsAccessDenied:
			return "EPERM"
		case windowsSharingViolation, windowsLockViolation:
			return "EBUSY"
		}
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "ENOENT"
	case errors.Is(err, fs.ErrExist):
		return "EEXIST"
	case errors.Is(err, fs.ErrPermission):
		return "EACCES"
	}
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return ""
	}
	switch errno {
	case syscall.ENOENT:
		return "ENOENT"
	case syscall.ENOTDIR:
		return "ENOTDIR"
	case syscall.EISDIR:
		return "EISDIR"
	case syscall.EPERM:
		return "EPERM"
	case syscall.EACCES:
		return "EACCES"
	case syscall.EBUSY:
		return "EBUSY"
	case syscall.EEXIST:
		return "EEXIST"
	case syscall.ELOOP:
		return "ELOOP"
	}
	return ""
}

// ErrorMessage is the message of a caught value.
func ErrorMessage(err error) string {
	if err == nil {
		return "undefined"
	}
	return err.Error()
}
