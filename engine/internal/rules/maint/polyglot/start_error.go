package polyglot

import (
	"errors"
	"io/fs"
	"os/exec"
	"runtime"
	"syscall"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// Windows errors for a path that is missing or too long, which libuv reports as ENOENT and ENAMETOOLONG.
const (
	windowsInvalidName      syscall.Errno = 123
	windowsFileNameTooLong  syscall.Errno = 206
	windowsInvalidDirectory syscall.Errno = 267
)

// startError is a failure to start ast-grep, as the spawn error Node reports.
type startError struct {
	binary string
	// code is ENOENT or ENAMETOOLONG, or "" for any other failure.
	code  string
	cause error
}

func (failure *startError) Error() string {
	return "could not start the ast-grep parser at " + failure.binary + ": " + failure.cause.Error()
}

func (failure *startError) Unwrap() error { return failure.cause }

// A failed parser is a coverage gap for its inputs, not a reason to discard other languages' findings.
func (s *scan) skipParserFailure(parser string, files []string, err error) {
	observed.Taint("ast-grep failed: " + err.Error())
	reason := "The " + parser + " parser failed: " + err.Error()
	var failure *startError
	if errors.As(err, &failure) && failure.code != "" {
		reason = "could not start the ast-grep parser at " + failure.binary + " (" + failure.code +
			"); a path over the platform limit can cause this"
	}
	for _, file := range files {
		s.unparsable = append(s.unparsable, unparsableFile{File: file, ParseError: file + ": " + reason})
	}
}

func newStartError(binary string, cause error) error {
	return &startError{binary: binary, code: startFailureCode(cause), cause: cause}
}

func startFailureCode(cause error) string {
	var errno syscall.Errno
	if errors.As(cause, &errno) {
		if errno == syscall.ENAMETOOLONG {
			return "ENAMETOOLONG"
		}
		if runtime.GOOS == "windows" {
			switch errno {
			case windowsFileNameTooLong:
				return "ENAMETOOLONG"
			case windowsInvalidName, windowsInvalidDirectory:
				return "ENOENT"
			}
		}
	}
	if errors.Is(cause, fs.ErrNotExist) || errors.Is(cause, exec.ErrNotFound) {
		return "ENOENT"
	}
	return ""
}
