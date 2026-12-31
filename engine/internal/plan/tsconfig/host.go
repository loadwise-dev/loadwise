package tsconfig

import (
	"errors"
	"io/fs"
	"maps"
	"path/filepath"
	"runtime"
	"sync"
	"unicode/utf16"
	"unsafe"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// EntryKind classifies a directory entry as fs.Dirent does.
type EntryKind int

const (
	// EntryOther is a socket, device or other entry a config never includes.
	EntryOther EntryKind = iota
	// EntryFile is a regular file.
	EntryFile
	// EntryDirectory is a regular directory.
	EntryDirectory
	// EntryLink is a symbolic link or junction, classified by what it points at.
	EntryLink
)

// DirEntry is one entry of a directory listing.
type DirEntry struct {
	Name string
	Kind EntryKind
}

// Host is the file system a config is parsed against: ts.sys with the probes project-host.ts installs.
type Host interface {
	// CurrentDirectory is process.cwd().
	CurrentDirectory() string
	// UseCaseSensitiveFileNames is ts.sys.useCaseSensitiveFileNames.
	UseCaseSensitiveFileNames() bool
	// FileExists stats path, following links, and reports a regular file.
	FileExists(path string) bool
	// DirectoryExists stats path, following links, and reports a directory.
	DirectoryExists(path string) bool
	// ReadFile returns the text ts.sys.readFile decodes, or false when the file cannot be read.
	ReadFile(path string) (string, bool)
	// Realpath is ts.sys.realpath: the native real path, or path itself when it cannot be resolved.
	Realpath(path string) string
	// ReadDir lists a directory without following links, like fs.readdirSync with file types.
	ReadDir(path string) ([]DirEntry, error)
}

// OSHost returns a Host on the real file system whose answers are cached for its lifetime, like the probes and
// probe snapshot of one Node check. It is safe for concurrent use.
func OSHost(currentDirectory string) Host {
	return OSHostSharing(currentDirectory, nil)
}

// OSHostSharing is OSHost listing directories through the check's shared directory reads.
func OSHostSharing(currentDirectory string, directories *files.Directories) Host {
	return OSHostSharingFS(currentDirectory, directories, nil)
}

// OSHostSharingFS is OSHostSharing that also reads file text and realpaths through sharedFS when non-nil,
// so the engine session reuses every file read performed during planning without re-reading from disk.
func OSHostSharingFS(currentDirectory string, directories *files.Directories, sharedFS vfs.FS) Host {
	return &osHost{
		currentDirectory: currentDirectory,
		directoryReads:   directories,
		sharedFS:         sharedFS,
		files:            map[string]bool{},
		directories:      map[string]bool{},
		texts:            map[string]textResult{},
		realpaths:        map[string]string{},
		listings:         map[string]*listingResult{},
	}
}

type textResult struct {
	text string
	ok   bool
}

type listingResult struct {
	done    chan struct{}
	entries []DirEntry
	err     error
	// panicked is the panic of the read.
	panicked any
}

type osHost struct {
	currentDirectory string
	directoryReads   *files.Directories
	sharedFS         vfs.FS
	mutex            sync.Mutex
	files            map[string]bool
	directories      map[string]bool
	texts            map[string]textResult
	realpaths        map[string]string
	listings         map[string]*listingResult
	failureRecord
}

// failureRecord are the source directories a parse could not read. Only visited ones affect coverage: resolution and
// prefetching can probe directories that a source scan will never include.
type failureRecord struct {
	failuresMutex  sync.Mutex
	sourceFailures map[string]error
}

func (record *failureRecord) recordSourceFailure(path string, err error) {
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	record.failuresMutex.Lock()
	defer record.failuresMutex.Unlock()
	if record.sourceFailures == nil {
		record.sourceFailures = map[string]error{}
	}
	record.sourceFailures[path] = err
}

func (record *failureRecord) SourceDirectoryFailures() map[string]error {
	record.failuresMutex.Lock()
	defer record.failuresMutex.Unlock()
	return maps.Clone(record.sourceFailures)
}

func (host *osHost) CurrentDirectory() string { return host.currentDirectory }

func (host *osHost) UseCaseSensitiveFileNames() bool {
	return runtime.GOOS != "windows" && runtime.GOOS != "darwin"
}

func cached[Value any](host *osHost, values map[string]Value, key string, compute func() Value) Value {
	host.mutex.Lock()
	value, ok := values[key]
	host.mutex.Unlock()
	if ok {
		return value
	}
	value = compute()
	host.mutex.Lock()
	values[key] = value
	host.mutex.Unlock()
	return value
}

func (host *osHost) FileExists(path string) bool {
	return cached(host, host.files, path, func() bool {
		info, err := observed.Stat(path)
		return err == nil && info.Mode().IsRegular()
	})
}

func (host *osHost) DirectoryExists(path string) bool {
	return cached(host, host.directories, path, func() bool {
		info, err := observed.Stat(path)
		return err == nil && info.IsDir()
	})
}

func (host *osHost) ReadFile(path string) (string, bool) {
	result := cached(host, host.texts, path, func() textResult {
		if host.sharedFS != nil {
			// The shared file system keeps files by their `/` spelling, which the engine's requests use.
			text, ok := host.sharedFS.ReadFile(filepath.ToSlash(path))
			if !ok {
				return textResult{}
			}
			return textResult{text: text, ok: true}
		}
		buffer, err := observed.ReadFile(path)
		if err != nil {
			return textResult{}
		}
		return textResult{text: decodeSourceBuffer(buffer), ok: true}
	})
	return result.text, result.ok
}

func (host *osHost) Realpath(path string) string {
	return cached(host, host.realpaths, path, func() string {
		if host.sharedFS != nil {
			if real := host.sharedFS.Realpath(path); real != "" {
				return real
			}
		}
		real, err := observed.Realpath(filepath.FromSlash(path))
		if err != nil {
			return path
		}
		return real
	})
}

func (host *osHost) ReadDir(path string) ([]DirEntry, error) {
	listing, started := host.listing(path)
	if started {
		listing.read(path, host.directoryReads)
	} else {
		<-listing.done
	}
	if listing.panicked != nil {
		panic(listing.panicked)
	}
	return listing.entries, listing.err
}

// PrefetchDirectories lists directories in the background so a walk that reaches them later does not wait.
func (host *osHost) PrefetchDirectories(paths []string) {
	for _, path := range paths {
		listing, started := host.listing(path)
		if !started {
			continue
		}
		go func() {
			prefetchSlots <- struct{}{}
			defer func() { <-prefetchSlots }()
			listing.read(path, host.directoryReads)
		}()
	}
}

// prefetchSlots bounds concurrent background listings, like the stat concurrency of probe-caches.ts.
var prefetchSlots = make(chan struct{}, 32)

// listing returns the listing of path, and whether the caller has to read it.
func (host *osHost) listing(path string) (*listingResult, bool) {
	host.mutex.Lock()
	defer host.mutex.Unlock()
	if listing, ok := host.listings[path]; ok {
		return listing, false
	}
	listing := &listingResult{done: make(chan struct{})}
	host.listings[path] = listing
	return listing, true
}

func (listing *listingResult) read(path string, directories *files.Directories) {
	defer close(listing.done)
	// Every reader of the listing raises the panic: it would end the process on a prefetching goroutine, and the others
	// would take the folder for an empty one.
	defer func() { listing.panicked = recover() }()
	children, ok := directories.Sorted(path)
	if !ok {
		var err error
		if children, err = observed.ReadDir(path); err != nil {
			listing.err = err
			return
		}
	}
	listing.entries = make([]DirEntry, len(children))
	for index, child := range children {
		listing.entries[index] = DirEntry{Name: child.Name(), Kind: entryKind(child.Type())}
	}
}

// directoryPrefetcher is implemented by hosts that can list directories ahead of a walk.
type directoryPrefetcher interface {
	PrefetchDirectories(paths []string)
}

func entryKind(mode fs.FileMode) EntryKind {
	switch {
	case mode&(fs.ModeSymlink|fs.ModeIrregular) != 0:
		return EntryLink
	case mode.IsDir():
		return EntryDirectory
	case mode.IsRegular():
		return EntryFile
	}
	return EntryOther
}

// decodeSourceBuffer returns the text ts.sys.readFile gives for these bytes: byte order marks select UTF-16
// (big-endian is swapped) or are stripped from UTF-8. The caller transfers ownership of buffer (from os.ReadFile)
// and must not mutate it afterwards.
func decodeSourceBuffer(buffer []byte) string {
	switch {
	case len(buffer) >= 2 && buffer[0] == 0xfe && buffer[1] == 0xff:
		return decodeUTF16(buffer[2:len(buffer)&^1], true)
	case len(buffer) >= 2 && buffer[0] == 0xff && buffer[1] == 0xfe:
		return decodeUTF16(buffer[2:], false)
	case len(buffer) >= 3 && buffer[0] == 0xef && buffer[1] == 0xbb && buffer[2] == 0xbf:
		buffer = buffer[3:]
	}
	if len(buffer) == 0 {
		return ""
	}
	return unsafe.String(unsafe.SliceData(buffer), len(buffer))
}

func decodeUTF16(buffer []byte, bigEndian bool) string {
	units := make([]uint16, len(buffer)/2)
	for index := range units {
		first, second := uint16(buffer[2*index]), uint16(buffer[2*index+1])
		if bigEndian {
			units[index] = first<<8 | second
		} else {
			units[index] = second<<8 | first
		}
	}
	return string(utf16.Decode(units))
}
