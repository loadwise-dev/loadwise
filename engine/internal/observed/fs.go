package observed

import (
	"errors"
	"os"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// diskFS is osvfs.FS() recording every path it is asked about. A write through it taints the record.
type diskFS struct {
	disk vfs.FS
}

var disk vfs.FS = &diskFS{disk: osvfs.FS()}

// FS is the operating system's file system. It is one value, so callers can compare with it.
func FS() vfs.FS {
	return disk
}

// UnrecordedFS is the operating system's file system without the recording, for a cache that records each question
// it answers from what it read: the engine's session lists a directory once to answer many existence probes, and
// records each probe (File, Directory) instead of the listing.
func UnrecordedFS() vfs.FS {
	return osvfs.FS()
}

func (fileSystem *diskFS) UseCaseSensitiveFileNames() bool {
	return fileSystem.disk.UseCaseSensitiveFileNames()
}

func (fileSystem *diskFS) FileExists(path string) bool {
	found := fileSystem.disk.FileExists(path)
	File(path, found)
	return found
}

func (fileSystem *diskFS) DirectoryExists(path string) bool {
	found := fileSystem.disk.DirectoryExists(path)
	Directory(path, found)
	return found
}

func (fileSystem *diskFS) Stat(path string) vfs.FileInfo {
	info := fileSystem.disk.Stat(path)
	fileSystem.answered(path, Entry, info != nil)
	return info
}

// answered records a question whose answer says only whether it succeeded. After a failure it asks the operating
// system why: a path that is missing now is recorded as missing, and the caller, who was told no more than that
// the path could not be used, would be told the same for as long as it stays missing.
func (fileSystem *diskFS) answered(path string, kind Kind, succeeded bool) {
	if !Active() {
		return
	}
	if succeeded {
		note(path, kind|Exists)
		return
	}
	_, err := os.Stat(path)
	if err == nil {
		err = errUnexplained
	}
	answered(path, kind, err)
}

var errUnexplained = errors.New("observed: a read failed on a path that exists")

func (fileSystem *diskFS) Realpath(path string) string {
	Path(path)
	return fileSystem.disk.Realpath(path)
}

func (fileSystem *diskFS) ReadFile(path string) (string, bool) {
	content, ok := fileSystem.disk.ReadFile(path)
	fileSystem.answered(path, Entry|Content, ok)
	return content, ok
}

// GetAccessibleEntries lists nothing for a directory that is not there, which a check asks of every folder above a
// project when it looks for packages. An empty answer is therefore explained like a failed read.
func (fileSystem *diskFS) GetAccessibleEntries(path string) vfs.Entries {
	entries := fileSystem.disk.GetAccessibleEntries(path)
	if len(entries.Files)+len(entries.Directories) > 0 {
		Read(path)
	} else {
		fileSystem.answered(path, Entry|Content, false)
	}
	return entries
}

// WalkDir records each directory before the walk lists it: the walk calls the function for a directory first.
func (fileSystem *diskFS) WalkDir(root string, walk vfs.WalkDirFunc) error {
	Read(root)
	if !Active() {
		return fileSystem.disk.WalkDir(root, walk)
	}
	return fileSystem.disk.WalkDir(root, func(path string, entry vfs.DirEntry, err error) error {
		if entry != nil && entry.IsDir() {
			Read(path)
		} else {
			Path(path)
		}
		return walk(path, entry, err)
	})
}

func (fileSystem *diskFS) WriteFile(path string, data string) error {
	Taint("a file was written: " + path)
	return fileSystem.disk.WriteFile(path, data)
}

func (fileSystem *diskFS) AppendFile(path string, data string) error {
	Taint("a file was written: " + path)
	return fileSystem.disk.AppendFile(path, data)
}

func (fileSystem *diskFS) Remove(path string) error {
	Taint("a file was removed: " + path)
	return fileSystem.disk.Remove(path)
}

func (fileSystem *diskFS) Chtimes(path string, accessed time.Time, modified time.Time) error {
	Taint("a file's times were changed: " + path)
	return fileSystem.disk.Chtimes(path, accessed, modified)
}
