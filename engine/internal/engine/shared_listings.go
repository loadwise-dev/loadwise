package engine

import (
	"sync/atomic"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// DirectoryReads are the folder reads the parts of a check share (files.Directories). KnownDirectory and
// DirectoryExists read nothing; AccessibleEntries reads a folder no part has read yet.
type DirectoryReads interface {
	KnownDirectory(path string) bool
	DirectoryExists(path string) (exists, known bool)
	// ListedFileSize is the size a listing gives a regular file; the file may have changed since.
	ListedFileSize(path string) (size int64, listed bool)
	AccessibleEntries(inner vfs.FS, path string) (vfs.Entries, bool)
}

// sharedListings lists folders through the reads the check's file inventory makes: the inventory walks the whole project,
// and opening every folder again takes as long as the walk.
type sharedListings struct {
	vfs.FS
	reads atomic.Pointer[DirectoryReads]
}

// ShareDirectories makes the session list folders through reads. They must be of the same check.
func (s *Session) ShareDirectories(reads DirectoryReads) {
	if s.fs.shared != nil {
		s.fs.shared.reads.Store(&reads)
	}
}

// knows reports a folder that is listed without reading the disk. A nil receiver knows none.
func (shared *sharedListings) knows(path string) bool {
	if shared == nil {
		return false
	}
	reads := shared.reads.Load()
	return reads != nil && (*reads).KnownDirectory(path)
}

// listsFileWithin reports a file listed as a regular one of at most limit bytes. A nil receiver lists none.
func (shared *sharedListings) listsFileWithin(path string, limit int64) bool {
	if shared == nil {
		return false
	}
	reads := shared.reads.Load()
	if reads == nil {
		return false
	}
	size, listed := (*reads).ListedFileSize(path)
	return listed && size <= limit
}

func (shared *sharedListings) DirectoryExists(path string) bool {
	if shared.knows(path) {
		return true
	}
	if reads := shared.reads.Load(); reads != nil {
		if exists, known := (*reads).DirectoryExists(path); known {
			return exists
		}
	}
	return shared.FS.DirectoryExists(path)
}

func (shared *sharedListings) GetAccessibleEntries(path string) vfs.Entries {
	if reads := shared.reads.Load(); reads != nil {
		if entries, listed := (*reads).AccessibleEntries(shared.FS, path); listed {
			return entries
		}
	}
	return shared.FS.GetAccessibleEntries(path)
}
