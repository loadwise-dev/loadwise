package files

import (
	"errors"
	"io/fs"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// kind is what fs.Dirent or fs.Stats tells about a path: libuv reports any Windows reparse point in a directory
// listing as a link, and lstat reports symbolic links and junctions as links.
type kind uint8

const (
	kindMissing kind = iota
	kindFile
	kindDirectory
	kindLink
	kindOther
)

type dirent struct {
	name string
	kind kind
}

// nodeError is a file-system failure carrying Node's error code, such as EPERM for a Windows access denial.
type nodeError struct {
	code    string
	syscall string
	path    string
	err     error
}

// nodeErrorDescriptions are libuv's texts of the codes a project's permissions and shape can cause.
var nodeErrorDescriptions = map[string]string{
	"EACCES": "permission denied", "ENOENT": "no such file or directory", "ENOTDIR": "not a directory",
	"EPERM": "operation not permitted",
}

func (failure *nodeError) Error() string {
	code := failure.code
	if description, ok := nodeErrorDescriptions[code]; ok {
		code += ": " + description + ","
	} else {
		code += ":"
	}
	return code + " " + failure.syscall + " '" + failure.path + "'"
}

func (failure *nodeError) Unwrap() error { return failure.err }

func newNodeError(err error, syscall, path string) error {
	return &nodeError{code: errorCode(err), syscall: syscall, path: path, err: err}
}

// codeOf is the Node error code of err, or "" when it carries none.
func codeOf(err error) string {
	var failure *nodeError
	if errors.As(err, &failure) {
		return failure.code
	}
	return errorCode(err)
}

// readDir is fs.readdirSync(directory, { withFileTypes: true }) in Node's order.
func readDir(directory string) ([]dirent, error) {
	handle, err := observed.Open(directory)
	if err != nil {
		return nil, newNodeError(err, "scandir", directory)
	}
	defer handle.Close()
	entries, err := handle.ReadDir(-1)
	if err != nil {
		return nil, newNodeError(err, "scandir", directory)
	}
	listing := make([]dirent, len(entries))
	for index, entry := range entries {
		listing[index] = dirent{name: entry.Name(), kind: direntKind(entry)}
	}
	sortListing(listing)
	return listing, nil
}

// exists is fs.existsSync, which follows links.
func exists(path string) bool {
	_, err := observed.Stat(path)
	return err == nil
}

// missing reports the lstat failures `throwIfNoEntry: false` turns into undefined.
func missing(err error) bool {
	code := errorCode(err)
	return code == "ENOENT" || code == "ENOTDIR"
}

func modeKind(mode fs.FileMode) kind {
	switch {
	case mode&fs.ModeSymlink != 0:
		return kindLink
	case mode.IsDir():
		return kindDirectory
	case mode.IsRegular():
		return kindFile
	}
	return kindOther
}
