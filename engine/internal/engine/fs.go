// Package engine loads the programs of a scan request in-process with typescript-go, runs the registered analyzers on
// them and builds the outcome of each job.
package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/cachedvfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/iovfs"
)

// The scan assumes the tree does not change while it runs, as the TypeScript engine's per-run probe caches do.

// scanFS is the file system every program of a scan shares. It reads each file once and answers existence questions
// from one cached listing per directory: module resolution probes several candidate names in every directory it
// visits, and on Windows each probe of a missing name costs as much as listing the directory once.
type scanFS struct {
	observedFS
	*scanCaches
	// scan is set once the scan that reads through the file system exists.
	scan *rule.Scan
	// onDisk says the files are the operating system's, so their bytes can be read as they are stored.
	onDisk bool
	// omitInputs is set before the scan starts when the caller will not cache job outcomes.
	omitInputs bool
	// listed reads the directory listings that answer existence probes. On disk it does not record what it reads
	// (internal/observed): each probe answered from a listing is recorded by itself, so that a check depends on the
	// names it asked about and not on everything else in the folder.
	listed vfs.FS
	// shared answers for the folders the check's file inventory has read; nil when not on disk.
	shared *sharedListings
}

// LoadwiseScan lets rule.ScanOf find the scan from the file system a rule reads through.
func (fileSystem *scanFS) LoadwiseScan() *rule.Scan {
	return fileSystem.scan
}

// LoadwiseMigrationCache lets schema.MigrationIndexes and schema.MigrationDeclarations share
// migration parses and directory scans across concurrent requests in one Session.
func (fileSystem *scanFS) LoadwiseMigrationCache() *schema.MigrationCache {
	return fileSystem.migrations
}

type fileContent struct {
	once       sync.Once
	text       string
	raw        []byte
	ok         bool
	digestOnce sync.Once
	digest     string
	utf8Once   sync.Once
	utf8Valid  bool
	// failure is the code Node names for the error of reading the file (rule.FailureCode), set when ok is false on a
	// disk file system.
	failure string
	// info is the metadata of the handle the disk read used, set when the read succeeded.
	info vfs.FileInfo
	// oversize is the file's size when a bounded read skipped its contents.
	oversize int64
}

func (content *fileContent) isValidUTF8() bool {
	content.utf8Once.Do(func() {
		content.utf8Valid = utf8.ValidString(content.text)
	})
	return content.utf8Valid
}

// The compiler can strip a BOM or decode UTF-16. Only unchanged, valid UTF-8 can stand in for the stored bytes.
func (content *fileContent) unchangedUTF8() bool {
	return content.ok && content.raw != nil && string(content.raw) == content.text && content.isValidUTF8()
}

type directoryListing struct {
	once sync.Once
	// loaded is set once the fields below are, for a reader that does not want to wait for them.
	loaded          atomic.Bool
	exists          bool
	entries         vfs.Entries
	files           map[string]struct{}
	directories     map[string]struct{}
	nonSymlinkNames map[string]string
	digestOnce      sync.Once
	digest          string
}

// scanCaches are what a scanFS read: a Session's requests share them, each through its own scanFS.
type scanCaches struct {
	contents   sync.Map // path -> *fileContent
	oversizes  sync.Map // path -> int64, separate so a full read still loads the file
	listings   sync.Map // directory -> *directoryListing
	realpaths  sync.Map // path -> *resolvedPath
	migrations *schema.MigrationCache
}

func newScanFS(inner vfs.FS) *scanFS {
	return &scanFS{observedFS: observedFS{FS: inner}, scanCaches: &scanCaches{migrations: schema.NewMigrationCache()}, listed: inner}
}

// sibling is a file system over the same files and caches that serves another scan.
func (fileSystem *scanFS) sibling() *scanFS {
	return &scanFS{observedFS: observedFS{FS: fileSystem.FS}, scanCaches: fileSystem.scanCaches, onDisk: fileSystem.onDisk, omitInputs: fileSystem.omitInputs,
		listed: fileSystem.listed, shared: fileSystem.shared}
}

// newDiskScanFS is the file system of a real scan.
func newDiskScanFS() *scanFS {
	fileSystem := newScanFS(bundled.WrapFS(cachedvfs.From(observed.FS())))
	fileSystem.onDisk = true
	fileSystem.shared = &sharedListings{FS: bundled.WrapFS(cachedvfs.From(observed.UnrecordedFS()))}
	fileSystem.listed = fileSystem.shared
	return fileSystem
}

// ReadFileBytes lets rule.ReadFileBytes read a file's bytes as they are stored: ReadFile drops a byte order mark and
// decodes UTF-16.
func (fileSystem *scanFS) ReadFileBytes(path string) ([]byte, bool) {
	content := fileSystem.content(path)
	if content.raw != nil {
		// The compiler's decoded string can share this backing array.
		return bytes.Clone(content.raw), true
	}
	return []byte(content.text), content.ok
}

// Only disk separators are interchangeable. Preserve case, including on
// systems that support per-directory case sensitivity.
func (fileSystem *scanFS) diskKey(path string) string {
	if fileSystem.onDisk {
		return filepath.ToSlash(path)
	}
	return path
}

func (fileSystem *scanFS) content(path string) *fileContent {
	fileSystem.watch.file(path)
	key := fileSystem.diskKey(path)
	loaded, found := fileSystem.contents.Load(key)
	if !found {
		loaded, _ = fileSystem.contents.LoadOrStore(key, &fileContent{})
	}
	content := loaded.(*fileContent)
	fileSystem.loadContent(path, content)
	// A sibling request may have populated the shared cache without needing a digest.
	if !fileSystem.omitInputs && content.ok && !bundled.IsBundled(path) {
		content.digestOnce.Do(func() {
			raw := content.raw
			if raw == nil {
				raw = []byte(content.text)
			}
			sum := sha256.Sum256(raw)
			content.digest = hex.EncodeToString(sum[:])
		})
	}
	return content
}

func (fileSystem *scanFS) loadContent(path string, content *fileContent) {
	content.once.Do(func() {
		if fileSystem.onDisk && !bundled.IsBundled(path) {
			content.readDisk(path, 0)
		} else {
			content.text, content.ok = fileSystem.FS.ReadFile(path)
		}
	})
}

// LoadFileUpTo lets rule.LoadFileUpTo put a file that is no larger than limit in the cache with one open, whose handle
// tells the size. A larger file is left unread.
func (fileSystem *scanFS) LoadFileUpTo(path string, limit int64) {
	key := fileSystem.diskKey(path)
	if _, known := fileSystem.contents.Load(key); known || !fileSystem.onDisk || bundled.IsBundled(path) {
		return
	}
	if size, known := fileSystem.oversizes.Load(key); known && limit > 0 && size.(int64) > limit {
		return
	}
	content := &fileContent{}
	content.once.Do(func() { content.readDisk(path, limit) })
	if content.oversize > 0 {
		fileSystem.oversizes.Store(key, content.oversize)
		return
	}
	fileSystem.contents.LoadOrStore(key, content)
}

// Match osvfs's bound on blocking reads when the compiler loads many roots concurrently.
const maxDiskReads = 128

var diskReads = core.NewLimitedSemaphore(maxDiskReads)

// diskRead captures the bytes, the failure and the handle's metadata before typescript-go decodes the text and drops
// the error.
type diskRead struct {
	fs.FS
	raw  []byte
	err  error
	info fs.FileInfo
	// limit is the size above which a file is not read, or 0.
	limit int64
	// most is how many bytes are read at most, or 0.
	most int64
}

// maxParsedSourceRead is enough of a JavaScript or TypeScript file for the parser to refuse it as too large, whatever
// follows: UTF-16 text can take twice the bytes of the UTF-8 it is decoded to. Without it a file of several gigabytes
// is held in memory only to be refused.
const maxParsedSourceRead = 2*parser.MaxSourceBytes + 4

func mostBytesOf(path string) int64 {
	if (tspath.HasTSFileExtension(path) || tspath.HasJSFileExtension(path)) && !tspath.IsDeclarationFileName(path) {
		return maxParsedSourceRead
	}
	return 0
}

var errOverLimit = errors.New("the file is larger than the limit of the read")

func (read *diskRead) ReadFile(name string) ([]byte, error) {
	read.raw, read.err = read.readFile(name)
	return read.raw, read.err
}

// readFile is os.ReadFile on the opened file, keeping the stat it sizes the buffer with.
func (read *diskRead) readFile(name string) ([]byte, error) {
	file, err := read.FS.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var size int64
	info, statErr := file.Stat()
	if statErr == nil {
		size = info.Size()
	}
	if read.limit > 0 && size > read.limit {
		read.info = info
		return nil, errOverLimit
	}
	var content io.Reader = file
	if read.most > 0 {
		content, size = io.LimitReader(file, read.most), min(size, read.most)
	}
	const minBuffer = 512
	capacity := 0
	if int64(int(size)) == size {
		capacity = int(size)
	}
	capacity = max(capacity+1, minBuffer)
	data := make([]byte, 0, capacity)
	for {
		n, err := content.Read(data[len(data):cap(data)])
		data = data[:len(data)+n]
		if err != nil {
			if err != io.EOF {
				return nil, err
			}
			if statErr == nil {
				read.info = info
			}
			return data, nil
		}
		if remaining := cap(data) - len(data); remaining == 0 || (size == 0 && remaining < minBuffer) {
			data = slices.Grow(data, minBuffer)
		}
	}
}

func (content *fileContent) readDisk(path string, limit int64) {
	defer diskReads.Acquire()()
	// Use the same root as osvfs, including drive and UNC roots. iovfs applies the compiler's BOM and UTF-16
	// decoding to this one read, so the source and the cache digest always belong to the same snapshot.
	normalized := tspath.NormalizePath(path)
	rootLength := tspath.GetRootLength(normalized)
	if rootLength == 0 {
		panic("vfs: path is not absolute: " + path)
	}
	read := &diskRead{FS: observed.DirFS(normalized[:rootLength]), limit: limit, most: mostBytesOf(path)}
	content.text, content.ok = iovfs.From(read, true).ReadFile("/" + normalized[rootLength:])
	if read.err == errOverLimit {
		content.oversize = read.info.Size()
		return
	}
	observed.Opened(normalized, read.err)
	if !content.ok {
		content.failure = rule.FailureCode(read.err)
		return
	}
	// Avoid retaining raw bytes when text already holds the exact valid UTF-8 source
	// (and the read was not capped by maxParsedSourceRead, which raw_text.go checks via len(raw)).
	if len(read.raw) == maxParsedSourceRead || string(read.raw) != content.text || !content.isValidUTF8() {
		content.raw = read.raw
	}
	content.info = read.info
}

// Stat answers a file the scan read on disk from the metadata of that read's handle, the same snapshot as its bytes:
// the maintainability scan stats every source it reads, and on Windows a path stat costs about as much as the read.
func (fileSystem *scanFS) Stat(path string) vfs.FileInfo {
	if loaded, read := fileSystem.contents.Load(fileSystem.diskKey(path)); read {
		content := loaded.(*fileContent)
		fileSystem.loadContent(path, content)
		if info := content.info; info != nil {
			fileSystem.watch.file(path)
			return info
		}
	}
	return fileSystem.observedFS.Stat(path)
}

// ReadFileOrFailure lets rule.ReadFileOrFailure name why a read failed (D16): the code of the error Node's readFileSync
// throws, so that noteUnreadable prints the same line on both engines.
func (fileSystem *scanFS) ReadFileOrFailure(path string) (string, string) {
	content := fileSystem.content(path)
	if content.ok {
		return content.text, ""
	}
	if content.failure != "" {
		return "", content.failure
	}
	return "", rule.FailureNoEntry
}

func (fileSystem *scanFS) ReadFile(path string) (string, bool) {
	content := fileSystem.content(path)
	return content.text, content.ok
}

func (fileSystem *scanFS) entryName(name string) string {
	return tspath.GetCanonicalFileName(name, fileSystem.UseCaseSensitiveFileNames())
}

// listingOf returns the listing of a directory, empty when the directory does not exist.
func (fileSystem *scanFS) listingOf(directory string) *directoryListing {
	key := fileSystem.diskKey(directory)
	loaded, found := fileSystem.listings.Load(key)
	if !found {
		loaded, _ = fileSystem.listings.LoadOrStore(key, &directoryListing{})
	}
	listing := loaded.(*directoryListing)
	listing.once.Do(func() {
		defer listing.loaded.Store(true)
		if !fileSystem.isDirectory(directory) {
			return
		}
		listing.exists = true
		listing.entries = fileSystem.listed.GetAccessibleEntries(directory)
		listing.files = make(map[string]struct{}, len(listing.entries.Files))
		listing.nonSymlinkNames = make(map[string]string, len(listing.entries.Files)+len(listing.entries.Directories))
		for _, name := range listing.entries.Files {
			key := fileSystem.entryName(name)
			listing.files[key] = struct{}{}
			if _, link := listing.entries.Symlinks[name]; !link {
				listing.nonSymlinkNames[key] = name
			}
		}
		listing.directories = make(map[string]struct{}, len(listing.entries.Directories))
		for _, name := range listing.entries.Directories {
			key := fileSystem.entryName(name)
			listing.directories[key] = struct{}{}
			if _, link := listing.entries.Symlinks[name]; !link {
				listing.nonSymlinkNames[key] = name
			}
		}
	})
	return listing
}

// A folder can look empty when the user may enter it but not list it. Even a readable
// listing omits alternate spellings such as Windows short names.
func (listing *directoryListing) mayHideEntry(name string) bool {
	if !listing.exists {
		return false
	}
	if len(listing.files) == 0 && len(listing.directories) == 0 {
		return true
	}
	return name != "." && name != ".." && !hasOneSpelling(name)
}

func (fileSystem *scanFS) isDirectory(directory string) bool {
	if fileSystem.onDisk {
		if exists, known := fileSystem.directoryFromListings(directory); known {
			return exists
		}
	}
	return fileSystem.listed.DirectoryExists(directory)
}

// Module resolution probes deep package paths even when a listing already rules out node_modules.
// Only a direct listing can confirm existence. A failed stat or an unreadable folder cannot prove absence.
func (fileSystem *scanFS) directoryFromListings(directory string) (exists, known bool) {
	// Cover node_modules/@scope/package/subpath without repeatedly hashing unbounded path prefixes.
	const maxListingProbes = 4
	current := directory
	for range maxListingProbes {
		parent, name, ok := splitEntry(current)
		if !ok || name == ".." {
			return false, false
		}
		loaded, found := fileSystem.listings.Load(fileSystem.diskKey(parent))
		if !found || !loaded.(*directoryListing).loaded.Load() || !loaded.(*directoryListing).exists {
			current = parent
			continue
		}
		listing := loaded.(*directoryListing)
		if _, listed := listing.directories[fileSystem.entryName(name)]; listed {
			return true, current == directory
		}
		return false, len(listing.nonSymlinkNames) > 0 && hasOneSpelling(name)
	}
	return false, false
}

// hasOneSpelling is whether a folder lists the name just as it is written here, but for its case. Windows also finds a
// folder by its short name and ignores dots and spaces at the end, and macOS composes accents in its own way.
func hasOneSpelling(name string) bool {
	return !strings.HasSuffix(name, ".") && !strings.HasSuffix(name, " ") &&
		!strings.ContainsFunc(name, func(character rune) bool { return character == '~' || character > unicode.MaxASCII })
}

// observedListing is listingOf for a caller that uses the whole listing: the check's record is told of that, or that no
// directory was there.
func (fileSystem *scanFS) observedListing(directory string) *directoryListing {
	listing := fileSystem.listingOf(directory)
	if listing.exists {
		observed.Read(directory)
	} else {
		observed.Directory(directory, false)
	}
	return listing
}

func (fileSystem *scanFS) listingDigest(directory string) string {
	listing := fileSystem.observedListing(directory)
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
		fileSystem.watch.file(path)
		return fileSystem.FS.FileExists(path)
	}
	listing := fileSystem.listingOf(directory)
	key := fileSystem.entryName(name)
	_, found := listing.files[key]
	if !found && listing.mayHideEntry(name) {
		found = fileSystem.FS.FileExists(path)
	}
	observed.File(path, found)
	if fileSystem.watch != nil {
		// Existence checks try both kinds, including on ancestor and temporary directories.
		// Only a confirmed directory is a probe. A missing file can have any extension.
		if _, folder := listing.directories[key]; folder && !found {
			fileSystem.watch.probe(path)
		} else {
			fileSystem.watch.file(path)
		}
	}
	return found
}

func (fileSystem *scanFS) DirectoryExists(path string) bool {
	fileSystem.watch.probe(path)
	directory, name, ok := splitEntry(path)
	if !ok || bundled.IsBundled(path) {
		return fileSystem.FS.DirectoryExists(path)
	}
	listing := fileSystem.listingOf(directory)
	_, found := listing.directories[fileSystem.entryName(name)]
	if !found && listing.mayHideEntry(name) {
		found = fileSystem.FS.DirectoryExists(path)
	}
	if name == ".." && !found {
		// No listing has this name, so the answer says nothing of the folder the path leads to once it is cleaned: an
		// import of `@site/../file` asks about node_modules/@site/.. in node_modules folders that do exist.
		observed.Directory(directory, listing.exists)
		return false
	}
	observed.Directory(path, found)
	return found
}

// Listing keys must stay absolute, including the separator in "/" and "C:/".
func trimNonRootSeparator(path string) string {
	if tspath.HasTrailingDirectorySeparator(path) && len(path) > tspath.GetRootLength(path) {
		return tspath.RemoveTrailingDirectorySeparator(path)
	}
	return path
}

func (fileSystem *scanFS) GetAccessibleEntries(path string) vfs.Entries {
	fileSystem.watch.listing(path)
	if bundled.IsBundled(path) {
		return fileSystem.FS.GetAccessibleEntries(path)
	}
	return fileSystem.observedListing(trimNonRootSeparator(path)).entries
}

// resolvedPath is one realpath answer. Goroutines that ask for the same path together wait for one resolution: the
// maintainability workers and concurrent jobs reach the same directories at about the same time.
type resolvedPath struct {
	once     sync.Once
	resolved string
	done     bool
}

func (fileSystem *scanFS) Realpath(path string) string {
	// Keep the requested spelling: a failed realpath returns its input unchanged.
	known, ok := fileSystem.realpaths.Load(path)
	if !ok {
		known, _ = fileSystem.realpaths.LoadOrStore(path, &resolvedPath{})
	}
	entry := known.(*resolvedPath)
	entry.once.Do(func() {
		if resolved, ok := fileSystem.listedRealpath(path); ok {
			entry.resolved = resolved
			entry.done = true
			return
		}
		entry.resolved = fileSystem.FS.Realpath(path)
		entry.done = true
	})
	if !entry.done {
		// The resolution panicked (a path that is not rooted). Every caller meets that panic itself, as before.
		return fileSystem.observedFS.Realpath(path)
	}
	fileSystem.watch.probe(path)
	fileSystem.watch.probe(entry.resolved)
	return entry.resolved
}

// PreloadRegularFile reads a file of at most limit bytes that a folder listing already read shows is a regular file and
// no link, so that Stat and the read that follow it are answered from one opened handle.
func (fileSystem *scanFS) PreloadRegularFile(path string, limit int64) {
	if fileSystem.onDisk && fileSystem.shared.listsFileWithin(path, limit) {
		fileSystem.content(path)
	}
}

// listedRealpath resolves a path that the listing of its folder, already read, shows is not a link: its real path is
// its folder's real path and the listed name, without asking the disk again.
func (fileSystem *scanFS) listedRealpath(path string) (string, bool) {
	if !fileSystem.onDisk || fileSystem.watch != nil || bundled.IsBundled(path) || !tspath.IsRootedDiskPath(path) {
		return "", false
	}
	trimmed := tspath.RemoveTrailingDirectorySeparator(fileSystem.diskKey(path))
	if tspath.NormalizePath(trimmed) != trimmed {
		return "", false
	}
	directory, name, ok := splitEntry(trimmed)
	if !ok {
		return "", false
	}
	if _, listed := fileSystem.listings.Load(directory); !listed && !fileSystem.shared.knows(directory) {
		return "", false
	}
	listing := fileSystem.listingOf(directory)
	if !listing.exists {
		return "", false
	}
	exactName, nonLink := listing.nonSymlinkNames[fileSystem.entryName(name)]
	if !nonLink {
		return "", false
	}
	observed.Found(path, true)
	return tspath.CombinePaths(fileSystem.Realpath(directory), exactName), true
}

// jobFS is one job's view of the scan's file system. It records every path the job read, probed, listed or resolved,
// which is exactly what the job's outcome can depend on.
type jobFS struct {
	*scanFS
	virtual map[string]string // canonical path -> text of a Vue or Svelte script block
	// program is set once the job's program is built.
	program  *rule.Program
	unshared bool
	mutex    sync.Mutex
	read     map[string]struct{}
	probed   map[string]struct{}
	listed   map[string]struct{}
	linked   map[string]string
}

func (fileSystem *jobFS) fork() *jobFS {
	view := &jobFS{scanFS: fileSystem.scanFS, virtual: fileSystem.virtual, unshared: true}
	if !fileSystem.omitInputs {
		view.read = map[string]struct{}{}
		view.probed = map[string]struct{}{}
		view.listed = map[string]struct{}{}
		view.linked = map[string]string{}
	}
	return view
}

func newJobFS(shared *scanFS, virtualScripts [][2]string) *jobFS {
	fileSystem := &jobFS{scanFS: shared}
	if !shared.omitInputs {
		fileSystem.read = map[string]struct{}{}
		fileSystem.probed = map[string]struct{}{}
		fileSystem.listed = map[string]struct{}{}
		fileSystem.linked = map[string]string{}
	}
	if len(virtualScripts) > 0 {
		fileSystem.virtual = make(map[string]string, len(virtualScripts))
		for _, script := range virtualScripts {
			fileSystem.virtual[fileSystem.virtualKey(script[0])] = script[1]
		}
	}
	return fileSystem
}

// Virtual scripts use the planner's JavaScript casing, which can differ from the compiler's disk keys.
func (fileSystem *scanFS) virtualKey(path string) string {
	path = tspath.NormalizeSlashes(path)
	if fileSystem.UseCaseSensitiveFileNames() {
		return path
	}
	return jskit.ToLowerCase(path)
}

func (fileSystem *jobFS) virtualScript(path string) (string, bool) {
	if len(fileSystem.virtual) == 0 {
		return "", false
	}
	text, found := fileSystem.virtual[fileSystem.virtualKey(path)]
	return text, found
}

// Compiler metadata probes of an overlaid script must not register its synthetic path on disk.
func (fileSystem *jobFS) skipVirtualWatch(path string) bool {
	if fileSystem.watch == nil {
		return false
	}
	_, virtual := fileSystem.virtualScript(path)
	return virtual
}

func (fileSystem *jobFS) record(set map[string]struct{}, path string) {
	if fileSystem.omitInputs || bundled.IsBundled(path) {
		return
	}
	if fileSystem.unshared {
		set[path] = struct{}{}
		return
	}
	fileSystem.mutex.Lock()
	set[path] = struct{}{}
	fileSystem.mutex.Unlock()
}

func (fileSystem *jobFS) ReadFile(path string) (string, bool) {
	if text, ok := fileSystem.virtualScript(path); ok {
		return text, true
	}
	fileSystem.record(fileSystem.read, path)
	return fileSystem.scanFS.ReadFile(path)
}

func (fileSystem *jobFS) ReadFileOrFailure(path string) (string, string) {
	if text, ok := fileSystem.virtualScript(path); ok {
		return text, ""
	}
	fileSystem.record(fileSystem.read, path)
	return fileSystem.scanFS.ReadFileOrFailure(path)
}

func (fileSystem *jobFS) LoadFileUpTo(path string, limit int64) {
	if _, virtual := fileSystem.virtualScript(path); !virtual {
		fileSystem.scanFS.LoadFileUpTo(path, limit)
	}
}

func (fileSystem *jobFS) ReadFileBytes(path string) ([]byte, bool) {
	if text, ok := fileSystem.virtualScript(path); ok {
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
	if _, ok := fileSystem.virtualScript(path); ok {
		return true
	}
	fileSystem.record(fileSystem.probed, path)
	return fileSystem.scanFS.FileExists(path)
}

func (fileSystem *jobFS) DirectoryExists(path string) bool {
	fileSystem.record(fileSystem.probed, path)
	if fileSystem.skipVirtualWatch(path) {
		return fileSystem.FS.DirectoryExists(path)
	}
	return fileSystem.scanFS.DirectoryExists(path)
}

func (fileSystem *jobFS) GetAccessibleEntries(path string) vfs.Entries {
	fileSystem.record(fileSystem.listed, trimNonRootSeparator(path))
	return fileSystem.scanFS.GetAccessibleEntries(path)
}

func (fileSystem *jobFS) Stat(path string) vfs.FileInfo {
	fileSystem.record(fileSystem.probed, path)
	if fileSystem.skipVirtualWatch(path) {
		return fileSystem.FS.Stat(path)
	}
	return fileSystem.scanFS.Stat(path)
}

func (fileSystem *jobFS) WalkDir(root string, walk vfs.WalkDirFunc) error {
	if fileSystem.omitInputs {
		return fileSystem.scanFS.WalkDir(root, walk)
	}
	return fileSystem.scanFS.WalkDir(root, func(path string, entry vfs.DirEntry, err error) error {
		if entry != nil && entry.IsDir() {
			fileSystem.record(fileSystem.listed, path)
		}
		return walk(path, entry, err)
	})
}

func (fileSystem *jobFS) Realpath(path string) string {
	var resolved string
	if fileSystem.skipVirtualWatch(path) {
		resolved = fileSystem.FS.Realpath(path)
	} else {
		resolved = fileSystem.scanFS.Realpath(path)
	}
	if !fileSystem.omitInputs && !bundled.IsBundled(path) {
		if fileSystem.unshared {
			fileSystem.linked[path] = resolved
		} else {
			fileSystem.mutex.Lock()
			fileSystem.linked[path] = resolved
			fileSystem.mutex.Unlock()
		}
	}
	return resolved
}

func (fileSystem *jobFS) mergeRecorded(read, probed, listed map[string]struct{}, linked map[string]string) {
	if fileSystem.omitInputs || (len(read) == 0 && len(probed) == 0 && len(listed) == 0 && len(linked) == 0) {
		return
	}
	fileSystem.mutex.Lock()
	defer fileSystem.mutex.Unlock()
	for path := range read {
		fileSystem.read[path] = struct{}{}
	}
	for path := range probed {
		fileSystem.probed[path] = struct{}{}
	}
	for path := range listed {
		fileSystem.listed[path] = struct{}{}
	}
	for path, resolved := range linked {
		fileSystem.linked[path] = resolved
	}
}

func sortedKeys(set map[string]struct{}) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
