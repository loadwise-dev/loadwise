package checkrun

// The messages Node gives a failed file system call, which the reports and failures quote.

import (
	"errors"
	iofs "io/fs"
	"os"
	"path/filepath"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

var nodeDescriptions = map[string]string{
	"EACCES": "permission denied", "EBUSY": "resource busy or locked", "EEXIST": "file already exists",
	"EISDIR": "illegal operation on a directory", "ELOOP": "too many symbolic links encountered",
	"ENOENT": "no such file or directory", "ENOTDIR": "not a directory", "EPERM": "operation not permitted",
}

// FileError formats a failed filesystem operation as the Node CLI would report it.
func FileError(err error) error {
	return errors.New(nodeMessage(err))
}

// nodeMessage is `CODE: description, syscall 'path'`; an error without a known code keeps its own message.
func nodeMessage(err error) string {
	code := system.ErrorCode(err)
	description, known := nodeDescriptions[code]
	if !known {
		return err.Error()
	}
	var pathError *iofs.PathError
	if errors.As(err, &pathError) {
		return code + ": " + description + ", " + pathError.Op + " '" + pathError.Path + "'"
	}
	var linkError *os.LinkError
	if errors.As(err, &linkError) {
		return code + ": " + description + ", " + linkError.Op + " '" + linkError.Old + "' -> '" + linkError.New + "'"
	}
	return err.Error()
}

// makeDirectories is fs.mkdirSync(directory, { recursive: true }), failing as Node does when a file is in the way.
func makeDirectories(directory string, mode os.FileMode) error {
	err := os.MkdirAll(directory, mode)
	if err == nil {
		return nil
	}
	if info, statErr := observed.Stat(directory); statErr == nil && !info.IsDir() {
		return errors.New("EEXIST: file already exists, mkdir '" + directory + "'")
	}
	for parent := filepath.Dir(directory); parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
		if info, statErr := observed.Stat(parent); statErr == nil && !info.IsDir() {
			return errors.New("ENOTDIR: not a directory, mkdir '" + directory + "'")
		}
	}
	return FileError(err)
}
