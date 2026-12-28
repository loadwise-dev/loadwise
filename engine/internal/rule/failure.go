package rule

import (
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"syscall"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// The failure codes noteUnreadable of lib/shared/reporting/coverage-notes.ts prints, as Node names them: the `code`
// of the error, else its `name`.
const (
	FailureNoEntry       = "ENOENT"
	FailureNotDirectory  = "ENOTDIR"
	FailureAccessDenied  = "EACCES"
	FailureNotPermitted  = "EPERM"
	FailureBusy          = "EBUSY"
	FailureSymlinkLoop   = "ELOOP"
	FailureIsDirectory   = "EISDIR"
	failureUnknownGoName = "Error"
)

// FailureCode is the `code` Node reports for the error of a failed file operation, so that the note about an
// unreadable path reads the same on both engines: EACCES, EPERM, EBUSY, ELOOP, EISDIR, ENOENT and ENOTDIR, else the
// Go name of the error type (the counterpart of `error.name`).
func FailureCode(failure error) string {
	if failure == nil {
		return ""
	}
	if errno, ok := errors.AsType[syscall.Errno](failure); ok {
		if code := errnoFailureCode(errno); code != "" {
			return code
		}
	}
	switch {
	case errors.Is(failure, fs.ErrNotExist):
		return FailureNoEntry
	case errors.Is(failure, fs.ErrPermission):
		return FailureAccessDenied
	}
	return goErrorName(failure)
}

// goErrorName is the type name of the error without package and pointer, `PathError` for *fs.PathError.
func goErrorName(failure error) string {
	name := reflect.TypeOf(failure).String()
	name = strings.TrimLeft(name, "*")
	if dot := strings.LastIndex(name, "."); dot >= 0 {
		name = name[dot+1:]
	}
	if name == "" {
		return failureUnknownGoName
	}
	return name
}

// failureFileSystem is implemented by the engine's file systems: the read, with the reason it failed.
type failureFileSystem interface {
	// ReadFileOrFailure returns the decoded text and an empty code, or an empty text and the failure code.
	ReadFileOrFailure(path string) (text string, code string)
}

// ReadFileOrFailure is fs.readFileSync(path, 'utf8') with the failure code of the error it throws, which
// noteUnreadable names in its note. The code is empty when the read succeeded.
func ReadFileOrFailure(fileSystem vfs.FS, path string) (text string, code string) {
	if reader, ok := fileSystem.(failureFileSystem); ok {
		return reader.ReadFileOrFailure(path)
	}
	text, ok := fileSystem.ReadFile(path)
	if ok {
		return text, ""
	}
	if fileSystem.DirectoryExists(path) {
		return "", FailureIsDirectory
	}
	if !fileSystem.FileExists(path) {
		return "", FailureNoEntry
	}
	return "", failureUnknownGoName
}

type limitedFileSystem interface {
	LoadFileUpTo(path string, limit int64)
}

// LoadFileUpTo prepares a caller that asks for the size of a file and then reads it when it is no larger than limit: the
// engine's file systems answer both from this one open. On Windows asking by path costs as much as the read.
func LoadFileUpTo(fileSystem vfs.FS, path string, limit int64) {
	if loader, ok := fileSystem.(limitedFileSystem); ok {
		loader.LoadFileUpTo(path, limit)
	}
}
