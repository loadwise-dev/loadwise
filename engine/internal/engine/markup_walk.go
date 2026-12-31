package engine

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// directoryWalker are shared folder reads that can also walk a project (files.Directories).
type directoryWalker interface {
	// WalkDir reports false, without having called walk, for a root it does not walk.
	WalkDir(root string, walk vfs.WalkDirFunc) (bool, error)
}

// WalkDir walks a project through the folder reads of the check's file inventory: a markup rule walks the whole project,
// which the inventory has just done. A session that watches its inputs, and one without an inventory, walks the disk.
func (fileSystem *scanFS) WalkDir(root string, walk vfs.WalkDirFunc) error {
	if walker := fileSystem.sharedDirectoryWalker(root); walker != nil {
		if walked, err := walker.WalkDir(root, walk); walked {
			return err
		}
	}
	return fileSystem.observedFS.WalkDir(root, walk)
}

// sharedDirectoryWalker is nil when root must be walked through this scan's own view of the files.
func (fileSystem *scanFS) sharedDirectoryWalker(root string) directoryWalker {
	if !fileSystem.onDisk || fileSystem.watch != nil || fileSystem.shared == nil || bundled.IsBundled(root) {
		return nil
	}
	reads := fileSystem.shared.reads.Load()
	if reads == nil {
		return nil
	}
	walker, _ := (*reads).(directoryWalker)
	return walker
}
