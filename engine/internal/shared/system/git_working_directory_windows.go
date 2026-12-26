package system

import (
	"errors"
	"syscall"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

const (
	// maxWorkingDirectory is the longest folder CreateProcess starts a program in: MAX_PATH less a separator and a NUL.
	maxWorkingDirectory = 258
	// errorDirectory is ERROR_DIRECTORY, which CreateProcess also gives for a folder with a longer path.
	errorDirectory = syscall.Errno(267)
)

// workingDirectoryTooLong reports whether a program did not start only because the path of its folder is too long.
func workingDirectoryTooLong(err error, directory string) bool {
	if !errors.Is(err, errorDirectory) || len(utf16.Encode([]rune(directory))) <= maxWorkingDirectory {
		return false
	}
	info, statErr := observed.Stat(directory)
	return statErr == nil && info.IsDir()
}
