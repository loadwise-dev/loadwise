// Package fixhistory is the review history store: where it
// lives, who may own it, and how its records are read and rewritten. Records are JavaScript JSON, so they are held as
// jsv values and written back with their keys in the order they were read.
package fixhistory

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// Suffixes of the stores beside the one a user's opt-in creates.
const (
	PendingSuffix      = ".pending"
	AgentOnlySuffix    = ".agent"
	ReversalOnlySuffix = ".reversal"
)

var (
	runFile    = regexp.MustCompile(`^\d{13}-\d{20}-[0-9a-f-]{36}\.json$`)
	reviewFile = regexp.MustCompile(`^\d{13}-\d{20}-[0-9a-f-]{36}\.review\.json$`)
)

// Storage is one history folder and the project root it belongs to.
type Storage struct {
	Root      string
	Directory string
}

// Resolve is path.resolve of one path against the current folder.
func Resolve(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return absolute
}

// RealPath is fs.realpathSync.native.
func RealPath(path string) (string, error) { return observed.Realpath(path) }

func realDirectory(directory string) string {
	if real, err := RealPath(directory); err == nil {
		return real
	}
	return Resolve(directory)
}

func exists(path string) bool {
	_, err := observed.Stat(path)
	return err == nil
}

func homeDirectory() string {
	home, _ := os.UserHomeDir()
	return home
}

// FindProjectRoot is the nearest package.json or Git work-tree root. The repository is the outer boundary, and neither
// the temporary folder nor the home folder is a project.
func FindProjectRoot(start string) string {
	directory := Resolve(start)
	home := realDirectory(homeDirectory())
	configRoot := ""
	fallback := func() string {
		if configRoot != "" {
			return configRoot
		}
		return directory
	}
	for candidate := directory; ; candidate = filepath.Dir(candidate) {
		if sharedcore.IsTempRoot(observed.FS(), candidate) || realDirectory(candidate) == home {
			return fallback()
		}
		if exists(filepath.Join(candidate, "package.json")) || exists(filepath.Join(candidate, ".git")) {
			return candidate
		}
		if configRoot == "" && (exists(filepath.Join(candidate, "tsconfig.json")) || exists(filepath.Join(candidate, "jsconfig.json"))) {
			configRoot = candidate
		}
		if filepath.Dir(candidate) == candidate {
			return fallback()
		}
	}
}

func stateSetting() string {
	if runtime.GOOS == "windows" {
		return "LOCALAPPDATA"
	}
	return "XDG_STATE_HOME"
}

func stateHome() string {
	if configured := os.Getenv(stateSetting()); configured != "" && filepath.IsAbs(configured) {
		return configured
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(homeDirectory(), "AppData", "Local")
	}
	return filepath.Join(homeDirectory(), ".local", "state")
}

// Within reports whether target is root or inside it.
func Within(root, target string) bool {
	relative, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative)
}

// IsLink is lstat().isSymbolicLink().
func IsLink(file string) bool { return fixwrite.IsLink(file) }

func privateEntry(file string, info fs.FileInfo) error {
	if IsLink(file) || !ownedAndClosed(info) {
		return errors.New("Expected a private, user-owned Loadwise history path: " + file)
	}
	return nil
}

// HistoryCandidates is the folders from the project root up to the Git top level. Outside Git, or when the walk reaches
// the home folder or a folder holding the Loadwise state, only the project root.
func HistoryCandidates(projectRoot string) []string {
	home := realDirectory(homeDirectory())
	base := stateHome()
	stateFolders := []string{filepath.Join(base, "loadwise"), filepath.Join(realDirectory(base), "loadwise")}
	var candidates []string
	for current := projectRoot; ; current = filepath.Dir(current) {
		if current == home || slices.ContainsFunc(stateFolders, func(folder string) bool { return Within(current, folder) }) {
			return []string{projectRoot}
		}
		candidates = append(candidates, current)
		if exists(filepath.Join(current, ".git")) {
			return candidates
		}
		if filepath.Dir(current) == current {
			return []string{projectRoot}
		}
	}
}

// historyRoots puts the root new history goes to first: the outermost candidate that has history, else the Git top
// level. The others follow so reads still find history stored per workspace package.
func historyRoots(project string) ([]string, error) {
	real, err := RealPath(FindProjectRoot(project))
	if err != nil {
		return nil, err
	}
	candidates := HistoryCandidates(real)
	writeRoot := candidates[len(candidates)-1]
	suffixes := []string{"", AgentOnlySuffix, ReversalOnlySuffix, PendingSuffix}
search:
	for index := len(candidates) - 1; index >= 0; index-- {
		for _, suffix := range suffixes {
			_, found, err := storageAt(candidates[index], suffix, false)
			if err != nil {
				return nil, err
			}
			if found {
				writeRoot = candidates[index]
				break search
			}
		}
	}
	roots := []string{writeRoot}
	for index := len(candidates) - 1; index >= 0; index-- {
		if candidates[index] != writeRoot {
			roots = append(roots, candidates[index])
		}
	}
	return roots, nil
}

// Existing is every existing store of one kind, the write root's first.
func Existing(project, suffix string) ([]Storage, error) {
	roots, err := historyRoots(project)
	if err != nil {
		return nil, err
	}
	var storages []Storage
	for _, root := range roots {
		storage, found, err := storageAt(root, suffix, false)
		if err != nil {
			return nil, err
		}
		if found {
			storages = append(storages, storage)
		}
	}
	return storages, nil
}

var errInsideProject = errors.New("Loadwise review history must be outside the project.")

func storageAt(root, suffix string, create bool) (Storage, bool, error) {
	sum := sha256.Sum256([]byte(root))
	parts := []string{"loadwise", "review-history", hex.EncodeToString(sum[:]) + suffix}
	base := stateHome()
	if Within(root, filepath.Join(append([]string{base}, parts...)...)) {
		return Storage{}, false, errInsideProject
	}
	if create {
		if err := os.MkdirAll(base, 0o700); err != nil {
			return Storage{}, false, err
		}
	}
	info, err := observed.Lstat(base)
	if errors.Is(err, fs.ErrNotExist) {
		return Storage{}, false, nil
	}
	if err != nil {
		return Storage{}, false, err
	}
	if IsLink(base) {
		return Storage{}, false, errors.New("Linked Loadwise state base. Set " + stateSetting() +
			" to an absolute user-owned state directory outside this project.")
	}
	if !info.IsDir() || !ownedStateBase(info) {
		return Storage{}, false, errors.New("Expected a user-owned local state directory: " + base)
	}
	directory, err := RealPath(base)
	if err != nil {
		return Storage{}, false, err
	}
	if Within(root, filepath.Join(append([]string{directory}, parts...)...)) {
		return Storage{}, false, errInsideProject
	}
	for _, part := range parts {
		directory = filepath.Join(directory, part)
		if create {
			if err := os.Mkdir(directory, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return Storage{}, false, err
			}
		}
		info, err := observed.Lstat(directory)
		if errors.Is(err, fs.ErrNotExist) {
			return Storage{}, false, nil
		}
		if err != nil {
			return Storage{}, false, err
		}
		if err := privateEntry(directory, info); err != nil {
			return Storage{}, false, err
		}
		if !info.IsDir() {
			return Storage{}, false, errors.New("Expected a review history directory: " + directory)
		}
	}
	return Storage{Root: root, Directory: directory}, true, nil
}

func invalidFile(file string) error { return errors.New("Invalid Loadwise history file: " + file) }

// readReceipt reads a private, regular file with one name that holds a JSON object.
func readReceipt(directory, name string) (*jsv.Object, error) {
	file := filepath.Join(directory, name)
	info, err := observed.Lstat(file)
	if err != nil {
		return nil, err
	}
	if err := privateEntry(file, info); err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, invalidFile(file)
	}
	if links, err := LinkCount(file); err != nil || links != 1 {
		return nil, invalidFile(file)
	}
	handle, err := observed.OpenNonBlocking(file)
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	opened, err := handle.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) {
		return nil, errors.New("Review history changed while opening: " + file)
	}
	text, err := io.ReadAll(handle)
	if err != nil {
		return nil, err
	}
	parsed, err := jsv.Parse(string(text))
	record, isObject := parsed.(*jsv.Object)
	if err != nil || !isObject {
		return nil, invalidFile(file)
	}
	return record, nil
}

type storedRecord struct {
	name   string
	root   string
	record *jsv.Object
}

func matchingFiles(directory string, pattern *regexp.Regexp) ([]string, error) {
	entries, err := observed.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if pattern.MatchString(entry.Name()) {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

// storedRecords is every record matching the pattern, oldest first, so later decisions replace earlier ones.
func storedRecords(histories []Storage, pattern *regexp.Regexp) ([]storedRecord, error) {
	type location struct{ directory, root, name string }
	var files []location
	for _, history := range histories {
		names, err := matchingFiles(history.Directory, pattern)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			files = append(files, location{history.Directory, history.Root, name})
		}
	}
	slices.SortStableFunc(files, func(left, right location) int { return strings.Compare(left.name, right.name) })
	records := make([]storedRecord, 0, len(files))
	for _, file := range files {
		record, err := readReceipt(file.directory, file.name)
		if err != nil {
			return nil, err
		}
		records = append(records, storedRecord{file.name, file.root, record})
	}
	return records, nil
}
