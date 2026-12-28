package engine

import (
	"sort"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// Each scan kind owns its own caches, but the caller watches one report across all kinds and jobs.
type inputWatch struct {
	files    sync.Map
	listings sync.Map
	probes   sync.Map
}

func observePath(paths *sync.Map, path string) {
	if path == "" || bundled.IsBundled(path) {
		return
	}
	path = tspath.NormalizeSlashes(path)
	if tspath.HasTrailingDirectorySeparator(path) && len(path) > tspath.GetRootLength(path) {
		path = tspath.RemoveTrailingDirectorySeparator(path)
	}
	if _, known := paths.Load(path); !known {
		paths.Store(path, struct{}{})
	}
}

func (watch *inputWatch) file(path string) {
	if watch != nil {
		observePath(&watch.files, path)
	}
}

func (watch *inputWatch) listing(path string) {
	if watch != nil {
		observePath(&watch.listings, path)
	}
}

func (watch *inputWatch) probe(path string) {
	if watch != nil {
		observePath(&watch.probes, path)
	}
}

func observedPaths(paths *sync.Map, excluded ...*sync.Map) []string {
	result := []string{}
	paths.Range(func(path, _ any) bool {
		for _, observed := range excluded {
			if _, found := observed.Load(path); found {
				return true
			}
		}
		result = append(result, path.(string))
		return true
	})
	sort.Strings(result)
	return result
}

func (watch *inputWatch) snapshot() *protocol.ObservedInputs {
	if watch == nil {
		return nil
	}
	// A later read or enumeration supersedes a probe, regardless of worker completion order.
	return &protocol.ObservedInputs{
		Files:    observedPaths(&watch.files),
		Listings: observedPaths(&watch.listings),
		Probes:   observedPaths(&watch.probes, &watch.files, &watch.listings),
	}
}

// observedFS provides direct reads for stability checks that must bypass the scan's caches.
// Cache implementations use the underlying FS for internal probes and directory listings.
type observedFS struct {
	vfs.FS
	watch *inputWatch
}

func (fileSystem *observedFS) ReadFile(path string) (string, bool) {
	fileSystem.watch.file(path)
	return fileSystem.FS.ReadFile(path)
}

func (fileSystem *observedFS) FileExists(path string) bool {
	fileSystem.watch.file(path)
	return fileSystem.FS.FileExists(path)
}

func (fileSystem *observedFS) DirectoryExists(path string) bool {
	fileSystem.watch.probe(path)
	return fileSystem.FS.DirectoryExists(path)
}

func (fileSystem *observedFS) GetAccessibleEntries(path string) vfs.Entries {
	fileSystem.watch.listing(path)
	return fileSystem.FS.GetAccessibleEntries(path)
}

func (fileSystem *observedFS) Stat(path string) vfs.FileInfo {
	info := fileSystem.FS.Stat(path)
	if fileSystem.watch != nil && info != nil && info.IsDir() {
		fileSystem.watch.probe(path)
	} else {
		fileSystem.watch.file(path)
	}
	return info
}

func (fileSystem *observedFS) Realpath(path string) string {
	resolved := fileSystem.FS.Realpath(path)
	fileSystem.watch.probe(path)
	fileSystem.watch.probe(resolved)
	return resolved
}

func (fileSystem *observedFS) WalkDir(root string, walk vfs.WalkDirFunc) error {
	if fileSystem.watch == nil {
		return fileSystem.FS.WalkDir(root, walk)
	}
	return fileSystem.FS.WalkDir(root, func(path string, entry vfs.DirEntry, err error) error {
		result := walk(path, entry, err)
		if entry == nil || (entry.IsDir() && result == nil) {
			fileSystem.watch.listing(path)
		} else if entry.IsDir() {
			fileSystem.watch.probe(path)
		} else if path == root {
			fileSystem.watch.file(path)
		}
		return result
	})
}
