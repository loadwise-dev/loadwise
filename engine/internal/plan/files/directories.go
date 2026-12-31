package files

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// Directories reads each directory once for one check and shares its entries between the file inventory, workspace
// discovery and the config parsers. Only successful reads are kept: a caller answers a failed read with its own read,
// so failures keep each caller's own errors. A later check, or a rescan after edits, needs new Directories. It is safe
// for concurrent use, and a nil *Directories reads nothing.
//
// A directory is read without telling the check's record (internal/observed), because its users depend on it to
// different degrees: each method records what it hands out, a whole listing or one entry.
type Directories struct {
	mu    sync.Mutex
	reads map[string]*directoryRead
}

type directoryRead struct {
	done chan struct{}
	ok   bool
	// entries are in the order the file system lists them; sorted is the os.ReadDir order, made on first use.
	entries    []fs.DirEntry
	sortedOnce sync.Once
	sorted     []fs.DirEntry
}

// NewDirectories returns an empty cache for one check.
func NewDirectories() *Directories {
	return &Directories{reads: map[string]*directoryRead{}}
}

// directoryKey is the cache key of an absolute directory, or false for a path the cache does not answer.
func directoryKey(directory string) (string, bool) {
	if !filepath.IsAbs(directory) {
		return "", false
	}
	key := filepath.Clean(directory)
	// Drive letters name the same volume in either case.
	if volume := filepath.VolumeName(key); len(volume) == 2 && volume[1] == ':' {
		key = strings.ToUpper(volume) + key[2:]
	}
	return key, true
}

// Read returns the entries of directory in the order the file system lists them, reading it on first use. False
// means the read failed or the path is not absolute; the caller reads it itself. The entries must not be modified.
func (directories *Directories) Read(directory string) ([]fs.DirEntry, bool) {
	read := directories.read(directory)
	if read == nil {
		return nil, false
	}
	observed.Read(directory)
	return read.entries, true
}

// Sorted is Read in name order, as os.ReadDir returns the entries.
func (directories *Directories) Sorted(directory string) ([]fs.DirEntry, bool) {
	sorted, ok := directories.sorted(directory)
	if ok {
		observed.Read(directory)
	}
	return sorted, ok
}

// sorted is Sorted for a caller that records the entries it uses itself.
func (directories *Directories) sorted(directory string) ([]fs.DirEntry, bool) {
	read := directories.read(directory)
	if read == nil {
		return nil, false
	}
	return read.inNameOrder(), true
}

func (read *directoryRead) inNameOrder() []fs.DirEntry {
	read.sortedOnce.Do(func() {
		read.sorted = slices.Clone(read.entries)
		slices.SortFunc(read.sorted, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	})
	return read.sorted
}

// Known returns the entries of a directory already read successfully, without reading it.
func (directories *Directories) Known(directory string) ([]fs.DirEntry, bool) {
	read := directories.known(directory)
	if read == nil {
		return nil, false
	}
	observed.Read(directory)
	return read.entries, true
}

// known is Known for a caller that records the entries it uses itself; nil when the directory was not read.
func (directories *Directories) known(directory string) *directoryRead {
	if directories == nil {
		return nil
	}
	key, ok := directoryKey(directory)
	if !ok {
		return nil
	}
	directories.mu.Lock()
	read := directories.reads[key]
	directories.mu.Unlock()
	if read == nil {
		return nil
	}
	select {
	case <-read.done:
	default:
		return nil
	}
	if !read.ok {
		return nil
	}
	return read
}

func (directories *Directories) read(directory string) *directoryRead {
	if directories == nil {
		return nil
	}
	key, ok := directoryKey(directory)
	if !ok {
		return nil
	}
	directories.mu.Lock()
	read := directories.reads[key]
	started := read == nil
	if started {
		read = &directoryRead{done: make(chan struct{})}
		directories.reads[key] = read
	}
	directories.mu.Unlock()
	if !started {
		<-read.done
		if read.ok {
			return read
		}
		return nil
	}
	directories.fill(read, key)
	if read.ok {
		return read
	}
	return nil
}

// fill reads the folder key, and forgets a read that fails. One that panics is a failed one to those who wait for it.
func (directories *Directories) fill(read *directoryRead, key string) {
	defer close(read.done)
	defer func() {
		if !read.ok {
			directories.mu.Lock()
			delete(directories.reads, key)
			directories.mu.Unlock()
		}
	}()
	read.entries, read.ok = readEntries(key)
}

// readEntries is os.ReadDir without its sort.
func readEntries(directory string) ([]fs.DirEntry, bool) {
	handle, err := os.Open(directory)
	if err != nil {
		observed.Opened(directory, err)
		return nil, false
	}
	defer handle.Close()
	entries, err := handle.ReadDir(-1)
	if err != nil {
		return nil, false
	}
	return entries, true
}

// RegularFile answers from a directory already read whether file is a regular file, following links, and its size,
// as os.Stat would: known is false when the listing cannot tell, such as for a link or a name the listing may spell
// differently.
func (directories *Directories) RegularFile(file string) (regular bool, size int64, known bool) {
	entries, ok := directories.Known(filepath.Dir(file))
	if !ok {
		return false, 0, false
	}
	name := filepath.Base(file)
	folded := false
	for _, entry := range entries {
		if entry.Name() == name {
			mode := entry.Type()
			switch {
			case mode.IsDir():
				return false, 0, true
			case mode.IsRegular():
				info, err := entry.Info()
				if err != nil || !info.Mode().IsRegular() {
					return false, 0, false
				}
				// The size is the file's own, which a record of the listing does not cover.
				observed.Path(file)
				return true, info.Size(), true
			}
			return false, 0, false
		}
		if strings.EqualFold(entry.Name(), name) {
			folded = true
		}
	}
	if folded || !plainName(name) {
		return false, 0, false
	}
	return false, 0, true
}

// KnownFile answers from a directory already read whether file is a regular file, following links, as RegularFile does,
// but depends on that one name and not on the rest of the folder.
func (directories *Directories) KnownFile(file string) (regular, known bool) {
	entry, known := directories.knownEntry(file)
	if !known {
		return false, false
	}
	if entry == nil {
		observed.Found(file, false)
		return false, true
	}
	switch mode := entry.Type(); {
	case mode.IsDir():
		observed.Directory(file, true)
		return false, true
	case mode.IsRegular():
		observed.File(file, true)
		return true, true
	}
	return false, false
}

// knownEntry is the entry of path in its folder's listing, when that was read; nil when the listing shows that nothing
// has that name. known is false when the listing cannot tell. The caller records what it uses.
func (directories *Directories) knownEntry(path string) (entry fs.DirEntry, known bool) {
	// filepath.Dir of a path that ends in a separator is the path itself, not the folder above.
	path = filepath.Clean(path)
	read := directories.known(filepath.Dir(path))
	if read == nil {
		return nil, false
	}
	name := filepath.Base(path)
	entries := read.inNameOrder()
	index, found := slices.BinarySearchFunc(entries, name, func(entry fs.DirEntry, name string) int {
		return strings.Compare(entry.Name(), name)
	})
	if found {
		return entries[index], true
	}
	respelled := slices.ContainsFunc(entries, func(other fs.DirEntry) bool { return strings.EqualFold(other.Name(), name) })
	return nil, !respelled && plainName(name)
}

// plainName reports a name no file system resolves to another entry: ASCII, without short-name, stream or wildcard
// characters, and without the trailing dots and spaces Windows strips.
func plainName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	for index := 0; index < len(name); index++ {
		char := name[index]
		if char >= 0x80 || char < 0x20 || strings.IndexByte(`~:*?"<>|\/`, char) >= 0 {
			return false
		}
	}
	last := name[len(name)-1]
	return last != '.' && last != ' '
}
