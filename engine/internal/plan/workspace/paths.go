package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	planfiles "github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// Paths keep Node's native spelling: backslashes on Windows, as path.join and path.resolve return them there.

// failure is what the TypeScript throws; Discover turns it into an error.
type failure struct{ message string }

func (f failure) Error() string { return f.message }

func throw(message string) { panic(failure{message: message}) }

// caught runs body and reports whether it threw, as a TypeScript `try { ... } catch {}`.
func caught(body func()) bool {
	_, thrown := thrownMessage(body)
	return thrown
}

func thrownMessage(body func()) (message string, thrown bool) {
	defer func() {
		if recovered := recover(); recovered != nil {
			thrownFailure, isFailure := recovered.(failure)
			if !isFailure {
				panic(recovered)
			}
			message, thrown = thrownFailure.message, true
		}
	}()
	body()
	return "", false
}

func joinPath(segments ...string) string { return filepath.Join(segments...) }

func terminalSafe(text string) string { return system.TerminalSafe(text) }

func resolveFrom(base string, segments ...string) string {
	resolved := base
	for _, segment := range segments {
		if segment == "" {
			continue
		}
		if filepath.IsAbs(segment) {
			resolved = segment
		} else {
			resolved = filepath.Join(resolved, segment)
		}
	}
	return filepath.Clean(resolved)
}

// relative is path.relative: the empty string for the same path, and the resolved target on another drive.
func relative(from string, to string) string {
	from, to = filepath.Clean(from), filepath.Clean(to)
	if from == to || runtime.GOOS == "windows" && strings.EqualFold(from, to) {
		return ""
	}
	result, err := filepath.Rel(from, to)
	if err != nil {
		return to
	}
	return result
}

func relativePosix(from string, to string) string {
	return filepath.ToSlash(relative(from, to))
}

// insideOrEqual is system.IsPathInsideOrEqual. Workspace discovery asks it about every pair of packages, so the usual
// "elsewhere" answer is read off the two strings before either path is resolved.
func insideOrEqual(parent string, child string) bool {
	return !plainlyOutside(parent, child) && system.IsPathInsideOrEqual(parent, child)
}

// plainlyOutside is true only when the text of two resolved paths already shows that child is not at or below parent.
// False leaves the question to path.relative, as do non-ASCII bytes, whose case folding it knows.
func plainlyOutside(parent string, child string) bool {
	shared := 0
	for ; shared < len(parent) && shared < len(child); shared++ {
		left, right := parent[shared], child[shared]
		if left >= utf8.RuneSelf || right >= utf8.RuneSelf {
			return false
		}
		if left != right && (runtime.GOOS != "windows" || lowerASCII(left) != lowerASCII(right)) {
			break
		}
	}
	if shared == len(parent) && (shared == len(child) || child[shared] == filepath.Separator) {
		return false
	}
	return isResolved(parent) && isResolved(child)
}

func lowerASCII(letter byte) byte {
	if letter >= 'A' && letter <= 'Z' {
		return letter + 'a' - 'A'
	}
	return letter
}

// isResolved is true for a rooted path that resolving leaves as it is. It also says false for names that start with a
// dot, which only costs the shortcut.
func isResolved(path string) bool {
	root := 0
	if runtime.GOOS == "windows" {
		if len(path) < 3 || path[1] != ':' || strings.IndexByte(path, '/') >= 0 {
			return false
		}
		root = 2
	}
	if len(path) <= root+1 || path[root] != filepath.Separator || path[len(path)-1] == filepath.Separator {
		return false
	}
	// One pass: a search for two bytes restarts at every separator, which costs more than reading them all.
	for index := root + 1; index < len(path); index++ {
		if path[index-1] == filepath.Separator && (path[index] == filepath.Separator || path[index] == '.') {
			return false
		}
	}
	return true
}

// fileKey is lib/shared/system/file-key.ts.
func fileKey(filename string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(filename)
	}
	return filename
}

func posixBase(file string) string {
	return file[strings.LastIndex(file, "/")+1:]
}

type statResult struct {
	info fs.FileInfo
	err  error
}

// files caches the stats and manifests one discovery reads, as Node's probe snapshot does for one scan.
type files struct {
	directories *planfiles.Directories
	stats       map[string]statResult
	lstats      map[string]statResult
	manifests   map[string]manifestResult
	reals       map[string]string
	entries     map[string][]os.DirEntry
}

type manifestResult struct {
	value map[string]any
	err   string
}

func newFiles(directories *planfiles.Directories) *files {
	return &files{
		directories: directories,
		stats:       map[string]statResult{},
		lstats:      map[string]statResult{},
		manifests:   map[string]manifestResult{},
		reals:       map[string]string{},
		entries:     map[string][]os.DirEntry{},
	}
}

func (cache *files) stat(filename string) (fs.FileInfo, error) {
	if known, ok := cache.stats[filename]; ok {
		return known.info, known.err
	}
	info, err := observed.Stat(filename)
	cache.stats[filename] = statResult{info, err}
	return info, err
}

func (cache *files) lstat(filename string) (fs.FileInfo, error) {
	if known, ok := cache.lstats[filename]; ok {
		return known.info, known.err
	}
	info, err := observed.Lstat(filename)
	cache.lstats[filename] = statResult{info, err}
	return info, err
}

// statIfPresent is fs.statSync(filename, { throwIfNoEntry: false }): nil for a missing entry, a throw otherwise.
func (cache *files) statIfPresent(filename string) fs.FileInfo {
	info, err := cache.stat(filename)
	if err == nil {
		return info
	}
	if isNoEntry(err) {
		return nil
	}
	throw(err.Error())
	return nil
}

func (cache *files) isFile(filename string) bool {
	if regular, known := cache.directories.KnownFile(filename); known {
		return regular
	}
	info := cache.statIfPresent(filename)
	return info != nil && info.Mode().IsRegular()
}

func (cache *files) isDirectory(filename string) bool {
	info := cache.statIfPresent(filename)
	return info != nil && info.IsDir()
}

// exists is fs.existsSync, which never throws.
func (cache *files) exists(filename string) bool {
	_, err := cache.stat(filename)
	return err == nil
}

func (cache *files) lstatIsDirectory(filename string) bool {
	info, err := cache.lstat(filename)
	return err == nil && info.IsDir()
}

func (cache *files) lstatIsFile(filename string) bool {
	info, err := cache.lstat(filename)
	return err == nil && info.Mode().IsRegular()
}

// readDirectory lists a folder in name order; an unreadable folder throws.
func (cache *files) readDirectory(directory string) []os.DirEntry {
	if known, ok := cache.entries[directory]; ok {
		return known
	}
	if entries, ok := cache.directories.Sorted(directory); ok {
		cache.entries[directory] = entries
		return entries
	}
	entries, err := observed.ReadDir(directory)
	if err != nil {
		throw(err.Error())
	}
	cache.entries[directory] = entries
	return entries
}

// readChildDirectory is lib/shared/system/project-files.ts readChildDirectory: a folder that vanished or cannot be
// read lists as empty.
func (cache *files) readChildDirectory(directory string) []os.DirEntry {
	var entries []os.DirEntry
	if caught(func() { entries = cache.readDirectory(directory) }) {
		return nil
	}
	return entries
}

func isNoEntry(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || isWindowsNotDirectory(err)
}

func isWindowsNotDirectory(err error) bool {
	var errno syscall.Errno
	// ERROR_DIRECTORY (267) and ERROR_INVALID_NAME (123) are how Windows reports a file used as a folder.
	return runtime.GOOS == "windows" && errors.As(err, &errno) && (errno == 267 || errno == 123)
}

// nativeRealpath follows Windows junctions, which filepath.EvalSymlinks leaves in place.
var nativeRealpath = observed.Realpath

// realpath is fs.realpathSync.native.
func (cache *files) realpath(filename string) (string, error) {
	if known, ok := cache.reals[filename]; ok {
		return known, nil
	}
	if real, ok := cache.realListedChild(filename); ok {
		cache.reals[filename] = real
		return real, nil
	}
	real, err := nativeRealpath(filename)
	if err != nil {
		return "", err
	}
	real, err = filepath.Abs(real)
	if err != nil {
		return "", err
	}
	cache.reals[filename] = real
	return real, nil
}

// realListedChild resolves an entry whose parent folder's real path and listing are already known. A plain file or
// folder entry is no link, so its real path is the parent's plus its listed name. A workspace pattern such as `**`
// visits every folder top-down, and each one would otherwise be opened to ask the system for its real path.
func (cache *files) realListedChild(filename string) (string, bool) {
	parent := filepath.Dir(filename)
	if parent == filename {
		return "", false
	}
	parentReal, known := cache.reals[parent]
	if !known {
		return "", false
	}
	name := filepath.Base(filename)
	entries := cache.entries[parent]
	index, found := slices.BinarySearchFunc(entries, name, func(entry os.DirEntry, target string) int {
		return strings.Compare(entry.Name(), target)
	})
	if !found {
		return "", false
	}
	if kind := entries[index].Type(); kind != 0 && kind != fs.ModeDir {
		return "", false
	}
	return filepath.Join(parentReal, name), true
}

// realDirectory is lib/shared/project-root.ts realDirectory.
func (cache *files) realDirectory(directory string) string {
	if real, err := cache.realpath(directory); err == nil {
		return real
	}
	return filepath.Clean(directory)
}

// realTarget is lib/shared/system/real-target.ts: links resolve even below a folder that does not exist yet.
func (cache *files) realTarget(filename string, depth int) string {
	if depth > 40 {
		throw("Too many levels of symbolic links")
	}
	real, err := cache.realpath(filename)
	if err == nil {
		return real
	}
	if !errors.Is(err, fs.ErrNotExist) {
		throw(err.Error())
	}
	root := filepath.VolumeName(filename)
	if len(filename) > len(root) && (filename[len(root)] == '\\' || filename[len(root)] == '/') {
		root = filename[:len(root)+1]
	}
	for len(filename) > len(root) && (strings.HasSuffix(filename, string(filepath.Separator)) || strings.HasSuffix(filename, "/")) {
		filename = filename[:len(filename)-1]
	}
	if filepath.Dir(filename) == filename {
		throw(err.Error())
	}
	parent := cache.realTarget(filepath.Dir(filename), depth)
	// Go reports a junction as irregular; lstat in Node reports it as a link.
	if info, lstatErr := observed.Lstat(filename); lstatErr == nil && info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
		target, readErr := observed.Readlink(filename)
		if readErr == nil {
			return cache.realTarget(resolveFrom(parent, target), depth+1)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			throw(readErr.Error())
		}
	}
	return filepath.Join(parent, filepath.Base(filename))
}

// temporaryDirectory is os.tmpdir() of Node: TEMP, then TMP, without a trailing separator.
func temporaryDirectory() string {
	if runtime.GOOS != "windows" {
		return os.TempDir()
	}
	for _, name := range []string{"TEMP", "TMP"} {
		if value := os.Getenv(name); value != "" {
			if len(value) > 1 && strings.HasSuffix(value, "\\") && !strings.HasSuffix(value, ":\\") {
				value = value[:len(value)-1]
			}
			return value
		}
	}
	return filepath.Join(os.Getenv("SystemRoot"), "temp")
}

// isTempRoot is lib/shared/project-root.ts isTempRoot.
func (cache *files) isTempRoot(directory string) bool {
	return cache.realDirectory(directory) == cache.realDirectory(temporaryDirectory())
}
