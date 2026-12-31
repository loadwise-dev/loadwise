package plan

import (
	"io/fs"
	"path/filepath"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
)

// fileStat is what the scan asks of a file: whether it is a regular file, following links, and its size.
type fileStat struct {
	regular bool
	size    int
}

// statCache answers fileStat by native path, filled from folder listings where it can: a Windows listing carries each
// entry's size and type, so one listing replaces a stat per file.
type statCache struct {
	mutex       sync.Mutex
	files       map[string]fileStat
	folders     map[string]bool
	directories *files.Directories
}

func newStatCache(directories *files.Directories) *statCache {
	return &statCache{files: map[string]fileStat{}, folders: map[string]bool{}, directories: directories}
}

func (cache *statCache) stat(file string) fileStat {
	cache.mutex.Lock()
	known, ok := cache.files[file]
	cache.mutex.Unlock()
	if ok {
		return known
	}
	key := resolveNative(file)
	cache.mutex.Lock()
	known, ok = cache.files[key]
	if ok {
		// Batching asks about the same spelling many times, and cleaning it costs more than the lookup.
		cache.files[file] = known
	}
	cache.mutex.Unlock()
	if ok {
		return known
	}
	var result fileStat
	if regular, size, listed := cache.directories.RegularFile(key); listed {
		result = fileStat{regular: regular, size: int(size)}
	} else if info, err := observed.Stat(key); err == nil && info.Mode().IsRegular() {
		result = fileStat{regular: true, size: int(info.Size())}
	}
	cache.mutex.Lock()
	cache.files[key] = result
	cache.mutex.Unlock()
	return result
}

// list records the regular files of folder. Links are left to stat, which follows them.
func (cache *statCache) list(folder string) {
	cache.mutex.Lock()
	listed := cache.folders[folder]
	cache.folders[folder] = true
	cache.mutex.Unlock()
	if listed {
		return
	}
	entries, ok := cache.directories.Read(folder)
	if !ok {
		read, err := observed.ReadDir(folder)
		if err != nil {
			return
		}
		entries = read
	}
	found := make(map[string]fileStat, len(entries))
	for _, entry := range entries {
		if entry.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 || entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		found[filepath.Join(folder, entry.Name())] = fileStat{regular: true, size: int(info.Size())}
	}
	cache.mutex.Lock()
	for key, value := range found {
		if _, ok := cache.files[key]; !ok {
			cache.files[key] = value
		}
	}
	cache.mutex.Unlock()
}
