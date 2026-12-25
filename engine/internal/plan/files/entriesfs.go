package files

import (
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// entriesFS answers GetAccessibleEntries of an osvfs file system from the check's shared directory reads.
type entriesFS struct {
	vfs.FS
	directories *Directories
}

// EntriesFS returns inner, an osvfs-backed file system, with its directory listings taken from directories.
func EntriesFS(inner vfs.FS, directories *Directories) vfs.FS {
	if directories == nil {
		return inner
	}
	return &entriesFS{FS: inner, directories: directories}
}

// vfsDirectory is a vfs path as the shared reads name the directory, false where osvfs would not read it as they do.
func vfsDirectory(path string) (string, bool) {
	normalized := tspath.NormalizePath(path)
	root := tspath.GetRootLength(normalized)
	// os.DirFS refuses these names, and the vfs then lists nothing.
	if root == 0 || strings.ContainsAny(normalized[root:], `\:`) {
		return "", false
	}
	return filepath.FromSlash(normalized), true
}

// sortedVFS is Sorted for a vfs path.
func (directories *Directories) sortedVFS(path string) ([]fs.DirEntry, bool) {
	directory, ok := vfsDirectory(path)
	if !ok {
		return nil, false
	}
	return directories.Sorted(directory)
}

// PlainEntry reports whether GetAccessibleEntries of the vfs directory path lists name as a directory or file that
// is no link; known is false when the shared reads cannot answer.
func (directories *Directories) PlainEntry(path, name string) (plain, known bool) {
	if directories == nil {
		return false, false
	}
	directory, ok := vfsDirectory(path)
	if !ok {
		return false, false
	}
	entries, ok := directories.sorted(directory)
	if !ok {
		return false, false
	}
	index, found := slices.BinarySearchFunc(entries, name, func(entry fs.DirEntry, name string) int {
		return strings.Compare(entry.Name(), name)
	})
	// The answer depends on this one entry, not on what else the directory holds: a walk up from the project asks
	// about each folder above it, the user's home included.
	entry := filepath.Join(directory, name)
	if !found {
		// Only a name that leads to no entry under another spelling, such as another case or a Windows short name,
		// is known to be missing.
		respelled := slices.ContainsFunc(entries, func(other fs.DirEntry) bool { return strings.EqualFold(other.Name(), name) })
		if respelled || !plainName(name) {
			observed.Path(entry)
		} else {
			observed.Found(entry, false)
		}
		return false, true
	}
	switch mode := entries[index].Type(); {
	case mode.IsDir():
		observed.Directory(entry, true)
	case mode.IsRegular():
		observed.File(entry, true)
	default:
		observed.Path(entry)
		return false, true
	}
	return true, true
}

func (fileSystem *entriesFS) GetAccessibleEntries(path string) vfs.Entries {
	entries, ok := fileSystem.directories.sortedVFS(path)
	if !ok {
		return fileSystem.FS.GetAccessibleEntries(path)
	}
	return accessibleEntries(fileSystem.FS, path, entries)
}

// KnownDirectory reports whether the vfs directory path was already read.
func (directories *Directories) KnownDirectory(path string) bool {
	directory, ok := vfsDirectory(path)
	return ok && directories.known(directory) != nil
}

// DirectoryExists answers from the listing of the folder above, when that was read, whether the vfs path is a directory;
// known is false when the listing cannot tell. The caller records what it uses.
func (directories *Directories) DirectoryExists(path string) (exists, known bool) {
	directory, ok := vfsDirectory(path)
	if !ok {
		return false, false
	}
	entry, known := directories.knownEntry(directory)
	switch {
	case !known:
		return false, false
	case entry == nil || entry.Type().IsRegular():
		return false, true
	}
	return entry.Type().IsDir(), entry.Type().IsDir()
}

// ListedFileSize is the size the listing of its folder gives a regular file, when that was read; a link is not listed.
func (directories *Directories) ListedFileSize(path string) (size int64, listed bool) {
	file, ok := vfsDirectory(path)
	if !ok {
		return 0, false
	}
	entry, _ := directories.knownEntry(file)
	if entry == nil || !entry.Type().IsRegular() {
		return 0, false
	}
	info, err := entry.Info()
	if err != nil {
		return 0, false
	}
	return info.Size(), true
}

// AccessibleEntries is GetAccessibleEntries of inner, an osvfs-backed file system, from the shared reads; false when the
// directory cannot be read through them. The caller records what it uses of the entries.
func (directories *Directories) AccessibleEntries(inner vfs.FS, path string) (vfs.Entries, bool) {
	directory, ok := vfsDirectory(path)
	if !ok {
		return vfs.Entries{}, false
	}
	entries, ok := directories.sorted(directory)
	if !ok {
		return vfs.Entries{}, false
	}
	return accessibleEntries(inner, path, entries), true
}

// accessibleEntries is what GetAccessibleEntries of inner lists for a directory with these entries.
func accessibleEntries(inner vfs.FS, path string, entries []fs.DirEntry) vfs.Entries {
	// The classification is osvfs's own, with its stats of links and reparse points.
	result := vfs.Entries{Symlinks: map[string]struct{}{}}
	add := func(name string, mode fs.FileMode, isLink bool) bool {
		switch {
		case mode.IsDir():
			result.Directories = append(result.Directories, name)
		case mode.IsRegular():
			result.Files = append(result.Files, name)
		default:
			return false
		}
		if isLink {
			result.Symlinks[name] = struct{}{}
		}
		return true
	}
	for _, entry := range entries {
		mode := entry.Type()
		if add(entry.Name(), mode, false) {
			continue
		}
		target := path + "/" + entry.Name()
		switch {
		case mode&fs.ModeSymlink != 0:
		case mode&fs.ModeIrregular != 0 && observed.IsSymlinkOrReparsePoint(filepath.FromSlash(target)):
		default:
			continue
		}
		if stat := inner.Stat(target); stat != nil {
			add(entry.Name(), stat.Mode(), true)
		}
	}
	return result
}
