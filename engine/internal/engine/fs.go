// Package engine loads the programs of a scan request in-process with typescript-go, runs the registered analyzers on
// them and builds the outcome of each job.
package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"sort"
	"strings"
	"sync"

	"github.com/microsoft/typescript-go/internal/bundled"
	"github.com/microsoft/typescript-go/internal/tspath"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/internal/vfs/cachedvfs"
	"github.com/microsoft/typescript-go/internal/vfs/osvfs"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

// The scan assumes the tree does not change while it runs, as the TypeScript engine's per-run probe caches do.

// scanFS is the file system every program of a scan shares. It reads each file once and answers existence questions
// from one cached listing per directory: module resolution probes several candidate names in every directory it
// visits, and on Windows each probe of a missing name costs as much as listing the directory once.
type scanFS struct {
	vfs.FS
	contents  sync.Map // path -> *fileContent
	listings  sync.Map // directory -> *directoryListing
	realpaths sync.Map // path -> string
	// scan is set once the scan that reads through the file system exists.
	scan *rule.Scan
	// onDisk says the files are the operating system's, so their bytes can be read as they are stored.
	onDisk bool
}

// LoadwiseScan lets rule.ScanOf find the scan from the file system a rule reads through.
func (fileSystem *scanFS) LoadwiseScan() *rule.Scan {
	return fileSystem.scan
}

type fileContent struct {
	once   sync.Once
	text   string
	ok     bool
	digest string
}

type directoryListing struct {
	once        sync.Once
	exists      bool
	entries     vfs.Entries
	files       map[string]struct{}
	directories map[string]struct{}
	digestOnce  sync.Once
	digest      string
}

func newScanFS(inner vfs.FS) *scanFS {
	return &scanFS{FS: inner}
}

// newDiskScanFS is the file system of a real scan.
func newDiskScanFS() *scanFS {
	fileSystem := newScanFS(bundled.WrapFS(cachedvfs.From(osvfs.FS())))
	fileSystem.onDisk = true
	return fileSystem
}

// ReadFileBytes lets rule.ReadFileBytes read a file's bytes as they are stored: ReadFile drops a byte order mark and
// decodes UTF-16.
func (fileSystem *scanFS) ReadFileBytes(path string) ([]byte, bool) {
	if fileSystem.onDisk && !bundled.IsBundled(path) {
		bytes, err := os.ReadFile(path)
		return bytes, err == nil
	}
	text, ok := fileSystem.ReadFile(path)
	return []byte(text), ok
}

func (fileSystem *scanFS) content(path string) *fileContent {
	loaded, _ := fileSystem.contents.LoadOrStore(path, &fileContent{})
	content := loaded.(*fileContent)
	content.once.Do(func() {
		content.text, content.ok = fileSystem.FS.ReadFile(path)
		if content.ok && !bundled.IsBundled(path) {
			content.digest = contentDigest(path, content.text)
		}
	})
	return content
}

// contentDigest is the SHA-256 of the file's bytes on disk. The decoded text equals those bytes unless the file starts
// with a byte order mark or is not UTF-8, and only then is the file read again.
func contentDigest(path string, text string) string {
	sum := sha256.Sum256([]byte(text))
	if raw, err := os.ReadFile(path); err == nil && len(raw) != len(text) {
		sum = sha256.Sum256(raw)
	}
	return hex.EncodeToString(sum[:])
}

func (fileSystem *scanFS) ReadFile(path string) (string, bool) {
	content := fileSystem.content(path)
	return content.text, content.ok
}

func (fileSystem *scanFS) entryName(name string) string {
	if fileSystem.UseCaseSensitiveFileNames() {
		return name
	}
	return strings.ToLower(name)
}

// listingOf returns the listing of a directory, empty when the directory does not exist.
func (fileSystem *scanFS) listingOf(directory string) *directoryListing {
	loaded, _ := fileSystem.listings.LoadOrStore(directory, &directoryListing{})
	listing := loaded.(*directoryListing)
	listing.once.Do(func() {
		if !fileSystem.FS.DirectoryExists(directory) {
			return
		}
		listing.exists = true
		listing.entries = fileSystem.FS.GetAccessibleEntries(directory)
		listing.files = make(map[string]struct{}, len(listing.entries.Files))
		for _, name := range listing.entries.Files {
			listing.files[fileSystem.entryName(name)] = struct{}{}
		}
		listing.directories = make(map[string]struct{}, len(listing.entries.Directories))
		for _, name := range listing.entries.Directories {
			listing.directories[fileSystem.entryName(name)] = struct{}{}
		}
	})
	return listing
}

// listingDigest follows listingDigest of lib/shared/analysis/scan-cache-job-inputs.ts.
func (fileSystem *scanFS) listingDigest(directory string) string {
	listing := fileSystem.listingOf(directory)
	listing.digestOnce.Do(func() {
		if !listing.exists {
			listing.digest = "missing"
			return
		}
		lines := make([]string, 0, len(listing.entries.Files)+len(listing.entries.Directories))
		entryType := func(name string, resolved string) string {
			if _, link := listing.entries.Symlinks[name]; link {
				return "l"
			}
			return resolved
		}
		for _, name := range listing.entries.Files {
			lines = append(lines, name+"\x00"+entryType(name, "f"))
		}
		for _, name := range listing.entries.Directories {
			lines = append(lines, name+"\x00"+entryType(name, "d"))
		}
		sort.Strings(lines)
		sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
		listing.digest = hex.EncodeToString(sum[:])
	})
	return listing.digest
}

// splitEntry returns the containing directory and the entry name, or ok false for a root, which has no containing
// directory to list.
func splitEntry(path string) (directory string, name string, ok bool) {
	trimmed := tspath.RemoveTrailingDirectorySeparator(path)
	directory = tspath.GetDirectoryPath(trimmed)
	if directory == trimmed || directory == "" {
		return "", "", false
	}
	return directory, tspath.GetBaseFileName(trimmed), true
}

func (fileSystem *scanFS) FileExists(path string) bool {
	directory, name, ok := splitEntry(path)
	if !ok || bundled.IsBundled(path) {
		return fileSystem.FS.FileExists(path)
	}
	_, found := fileSystem.listingOf(directory).files[fileSystem.entryName(name)]
	return found
}

func (fileSystem *scanFS) DirectoryExists(path string) bool {
	directory, name, ok := splitEntry(path)
	if !ok || bundled.IsBundled(path) {
		return fileSystem.FS.DirectoryExists(path)
	}
	_, found := fileSystem.listingOf(directory).directories[fileSystem.entryName(name)]
	return found
}

func (fileSystem *scanFS) GetAccessibleEntries(path string) vfs.Entries {
	if bundled.IsBundled(path) {
		return fileSystem.FS.GetAccessibleEntries(path)
	}
	return fileSystem.listingOf(tspath.RemoveTrailingDirectorySeparator(path)).entries
}

func (fileSystem *scanFS) Realpath(path string) string {
	if known, ok := fileSystem.realpaths.Load(path); ok {
		return known.(string)
	}
	resolved := fileSystem.FS.Realpath(path)
	fileSystem.realpaths.Store(path, resolved)
	return resolved
}

// jobFS is one job's view of the scan's file system. It records every path the job read, probed, listed or resolved,
// which is exactly what the job's outcome can depend on.
type jobFS struct {
	*scanFS
	virtual map[string]string // canonical path -> text of a Vue or Svelte script block
	// program is set once the job's program is built.
	program *rule.Program
	mutex   sync.Mutex
	read    map[string]struct{}
	probed  map[string]struct{}
	listed  map[string]struct{}
	linked  map[string]string
}

func newJobFS(shared *scanFS, virtualScripts [][2]string) *jobFS {
	fileSystem := &jobFS{
		scanFS: shared,
		read:   map[string]struct{}{},
		probed: map[string]struct{}{},
		listed: map[string]struct{}{},
		linked: map[string]string{},
	}
	if len(virtualScripts) > 0 {
		fileSystem.virtual = make(map[string]string, len(virtualScripts))
		for _, script := range virtualScripts {
			fileSystem.virtual[virtualKey(script[0])] = script[1]
		}
	}
	return fileSystem
}

// virtualKey matches canonicalFileName(path.resolve(file)) on a case-insensitive file system: Node sends the keys in
// that form, with the platform's separators.
func virtualKey(path string) string {
	return strings.ToLower(strings.ReplaceAll(path, "\\", "/"))
}

func (fileSystem *jobFS) record(set map[string]struct{}, path string) {
	if bundled.IsBundled(path) {
		return
	}
	fileSystem.mutex.Lock()
	set[path] = struct{}{}
	fileSystem.mutex.Unlock()
}

func (fileSystem *jobFS) ReadFile(path string) (string, bool) {
	if text, ok := fileSystem.virtual[virtualKey(path)]; ok {
		return text, true
	}
	fileSystem.record(fileSystem.read, path)
	return fileSystem.scanFS.ReadFile(path)
}

func (fileSystem *jobFS) ReadFileBytes(path string) ([]byte, bool) {
	if text, ok := fileSystem.virtual[virtualKey(path)]; ok {
		return []byte(text), true
	}
	fileSystem.record(fileSystem.read, path)
	return fileSystem.scanFS.ReadFileBytes(path)
}

// LoadwiseProgram lets rule.ProgramOfFS find the program that reads through the job's file system.
func (fileSystem *jobFS) LoadwiseProgram() *rule.Program {
	return fileSystem.program
}

func (fileSystem *jobFS) FileExists(path string) bool {
	// The native program loader asks whether a root exists before it reads it, which ts.createProgram does not.
	if _, ok := fileSystem.virtual[virtualKey(path)]; ok {
		return true
	}
	fileSystem.record(fileSystem.probed, path)
	return fileSystem.scanFS.FileExists(path)
}

func (fileSystem *jobFS) DirectoryExists(path string) bool {
	fileSystem.record(fileSystem.probed, path)
	return fileSystem.scanFS.DirectoryExists(path)
}

func (fileSystem *jobFS) GetAccessibleEntries(path string) vfs.Entries {
	fileSystem.record(fileSystem.listed, tspath.RemoveTrailingDirectorySeparator(path))
	return fileSystem.scanFS.GetAccessibleEntries(path)
}

func (fileSystem *jobFS) Stat(path string) vfs.FileInfo {
	fileSystem.record(fileSystem.probed, path)
	return fileSystem.scanFS.Stat(path)
}

func (fileSystem *jobFS) WalkDir(root string, walk vfs.WalkDirFunc) error {
	return fileSystem.scanFS.WalkDir(root, func(path string, entry vfs.DirEntry, err error) error {
		if entry != nil && entry.IsDir() {
			fileSystem.record(fileSystem.listed, path)
		}
		return walk(path, entry, err)
	})
}

func (fileSystem *jobFS) Realpath(path string) string {
	resolved := fileSystem.scanFS.Realpath(path)
	if !bundled.IsBundled(path) {
		fileSystem.mutex.Lock()
		fileSystem.linked[path] = resolved
		fileSystem.mutex.Unlock()
	}
	return resolved
}

func sortedKeys(set map[string]struct{}) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
