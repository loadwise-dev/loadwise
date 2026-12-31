package files

import (
	"io/fs"
	"path/filepath"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// WalkDir is WalkDir of an osvfs file system with the entries of each folder taken from the shared reads: the inventory
// has read most of the project already, and opening every folder again costs more than the walk itself. It visits the
// same entries in the same order, and a folder the shared reads cannot answer is read as osvfs reads it. It reports
// false, without having called walk, for a root it does not walk.
//
// The entries may be shared with other walks at the same time; no walk changes them.
func (directories *Directories) WalkDir(root string, walk vfs.WalkDirFunc) (bool, error) {
	normalized := tspath.NormalizePath(root)
	volume := normalized[:tspath.GetRootLength(normalized)]
	if directories == nil || !filepath.IsAbs(filepath.FromSlash(volume)) {
		return false, nil
	}
	below := tspath.RemoveTrailingDirectorySeparator(normalized[len(volume):])
	if below == "" {
		below = "."
	}
	// The record is told what osvfs behind observed.FS tells it: the listing of every folder and the kind of the rest.
	observed.Read(root)
	return true, fs.WalkDir(&sharedTree{FS: observed.DirFS(volume), volume: volume, directories: directories}, below,
		func(path string, entry fs.DirEntry, err error) error {
			if path == "." {
				path = ""
			}
			path = volume + path
			if entry != nil && entry.IsDir() {
				observed.Read(path)
			} else {
				observed.Path(path)
			}
			return walk(path, entry, err)
		})
}

// sharedTree is a volume whose folders are listed through the shared reads.
type sharedTree struct {
	fs.FS
	volume      string
	directories *Directories
}

// Stat keeps the direct stat of the volume, which the embedded interface hides.
func (tree *sharedTree) Stat(name string) (fs.FileInfo, error) {
	return fs.Stat(tree.FS, name)
}

func (tree *sharedTree) ReadDir(name string) ([]fs.DirEntry, error) {
	path := tree.volume
	if name != "." {
		path += name
	}
	if directory, ok := vfsDirectory(path); ok {
		if entries, ok := tree.directories.sorted(directory); ok {
			return entries, nil
		}
	}
	return fs.ReadDir(tree.FS, name)
}
