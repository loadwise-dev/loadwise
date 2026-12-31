package observed

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/nativepath"
)

// The functions below are the standard library's, recording the path and whether it was there.

// ReadFile is os.ReadFile.
func ReadFile(name string) ([]byte, error) {
	content, err := os.ReadFile(name)
	answered(name, Entry|Content, err)
	return content, err
}

// Open is os.Open, of a file or of a directory to list.
func Open(name string) (*os.File, error) {
	file, err := os.Open(name)
	answered(name, Entry|Content, err)
	return file, err
}

// OpenNonBlocking allows callers to check the opened file type without waiting for a FIFO writer.
func OpenNonBlocking(name string) (*os.File, error) {
	file, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	answered(name, Entry|Content, err)
	return file, err
}

// ReadDir is os.ReadDir.
func ReadDir(name string) ([]os.DirEntry, error) {
	entries, err := os.ReadDir(name)
	answered(name, Entry|Content, err)
	return entries, err
}

// Stat is os.Stat.
func Stat(name string) (os.FileInfo, error) {
	info, err := os.Stat(name)
	answered(name, Entry, err)
	return info, err
}

// Lstat is os.Lstat. A link counts as there only if its target is, so a dangling link is left unanswered.
func Lstat(name string) (os.FileInfo, error) {
	info, err := os.Lstat(name)
	if err == nil && info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
		Path(name)
		return info, err
	}
	answered(name, Entry, err)
	return info, err
}

// Readlink is os.Readlink.
func Readlink(name string) (string, error) {
	Path(name)
	return os.Readlink(name)
}

// EvalSymlinks is filepath.EvalSymlinks.
func EvalSymlinks(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	answered(path, Entry, err)
	return resolved, err
}

// Realpath is nativepath.Realpath: fs.realpathSync.native, which also follows Windows junctions.
func Realpath(path string) (string, error) {
	resolved, err := nativepath.Realpath(path)
	answered(path, Entry, err)
	return resolved, err
}

// IsSymlinkOrReparsePoint is nativepath.IsSymlinkOrReparsePoint.
func IsSymlinkOrReparsePoint(path string) bool {
	Path(path)
	return nativepath.IsSymlinkOrReparsePoint(path)
}

// LookPath is exec.LookPath of a path, not of a bare program name: a search of PATH is not recorded.
func LookPath(file string) (string, error) {
	Path(file)
	return exec.LookPath(file)
}

// Glob is filepath.Glob for a pattern whose only wildcards are in its last element.
func Glob(pattern string) ([]string, error) {
	Read(filepath.Dir(pattern))
	return filepath.Glob(pattern)
}

// DirFS is os.DirFS for a caller that reports each file it opens below root with Opened.
func DirFS(root string) fs.FS {
	return os.DirFS(root)
}

// Opened records a read of the file at path that this package did not make, with the error it ended in.
func Opened(path string, err error) {
	answered(path, Entry|Content, err)
}

// Looked records a question about what is at path that this package did not ask, with the error it ended in.
func Looked(path string, err error) {
	answered(path, Entry, err)
}
