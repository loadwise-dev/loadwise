package files

import (
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// GitEntries is GitEntries of types/git-entry-source.ts: the paths Git lists under a directory, relative to it, and
// the ones it records as symbolic links.
type GitEntries struct {
	Entries []string
	Links   map[string]bool
}

// GitSource is a GitEntrySource: the known Git entries of an absolute directory, or false to list it with Git.
type GitSource interface {
	GitEntries(directory string) (GitEntries, bool)
}

// WorkingTree remembers, for one check, the Git listing of each directory and the file-system probes the inventory
// makes, as withSharedWorkingTree and probe-snapshot.ts do: every List sharing it runs `git ls-files` once per
// directory and reads each directory once. A later check, or a rescan after edits, needs a new WorkingTree. It is
// safe for concurrent use.
//
// The listing is `git ls-files -s -v --cached --others --exclude-standard -z -- .`. By default only the index comes
// from Git and the untracked files from a parallel walk applying Git's exclude rules, which falls back to Git
// wherever it meets a case it does not reproduce; GitUntracked makes Git list them itself.
type WorkingTree struct {
	GitUntracked bool

	mu          sync.Mutex
	directories *Directories
	probes      map[string]func() (gitResult, gitResult)
	listings    map[string]*listing
	dirs        map[string]*dirListing
	stats       map[string]kind
	exists      map[string]bool
}

// listing is one Git listing, made by the first caller of result. A listing that panicked panics again for each caller:
// remembered as done, it would pass for an empty folder.
type listing struct {
	result func() gitResult
}

// dirListing is one directory read; a failed read keeps err and is read again when its entries are needed.
type dirListing struct {
	entries []dirent
	byName  map[string]kind
	err     error
}

// NewWorkingTree returns an empty cache for one check.
func NewWorkingTree() *WorkingTree {
	return &WorkingTree{
		directories: NewDirectories(),
		probes:      map[string]func() (gitResult, gitResult){},
		listings:    map[string]*listing{},
		dirs:        map[string]*dirListing{},
		stats:       map[string]kind{},
		exists:      map[string]bool{},
	}
}

// Directories are the directory reads of this tree, for the other readers of the same check to share.
func (tree *WorkingTree) Directories() *Directories {
	return tree.directories
}

// readDir is readDir through the shared directory reads; a failed shared read is read again for its error.
func (tree *WorkingTree) readDirShared(directory string) ([]dirent, error) {
	entries, ok := tree.directories.Read(directory)
	if !ok {
		return readDir(directory)
	}
	listing := make([]dirent, len(entries))
	for index, entry := range entries {
		listing[index] = dirent{name: entry.Name(), kind: direntKind(entry)}
	}
	sortListing(listing)
	return listing, nil
}

// listWorkingTree is listWorkingTree of git-inventory.ts for an absolute directory.
func (tree *WorkingTree) listWorkingTree(directory string) gitResult {
	key := filepath.Clean(directory)
	tree.mu.Lock()
	entry := tree.listings[key]
	if entry == nil {
		entry = &listing{result: sync.OnceValue(func() gitResult { return tree.runListing(directory) })}
		tree.listings[key] = entry
	}
	tree.mu.Unlock()
	return entry.result()
}

func (tree *WorkingTree) runListing(directory string) gitResult {
	if !tree.GitUntracked {
		if result, ok := nativeListing(directory, tree); ok {
			return result
		}
	}
	result := explainFailure(directory, runGit(directory, listingArguments, listingBuffer))
	if result.status == 0 {
		result.unopened = system.UnopenedDirectories(result.stderr, func() string {
			return runGit(directory, []string{"rev-parse", "--show-prefix"}, defaultGitBuffer).stdout
		})
	}
	return result
}

// GitEntries answers from a listing this tree already made, as withSharedWorkingTree's source does. A listing that left
// out folders is not one, because its answer could not say so.
func (tree *WorkingTree) GitEntries(directory string) (GitEntries, bool) {
	tree.mu.Lock()
	entry := tree.listings[filepath.Clean(directory)]
	tree.mu.Unlock()
	if entry == nil {
		return GitEntries{}, false
	}
	result := entry.result()
	if result.status != 0 || len(result.unopened) > 0 {
		return GitEntries{}, false
	}
	entries, links, complete := workingTreeEntries(result.stdout)
	return GitEntries{Entries: entries, Links: links}, complete
}

// CleanListing lists an absolute directory as Git does, or answers false when that fails or warns.
func (tree *WorkingTree) CleanListing(directory string) (GitEntries, bool) {
	result := tree.listWorkingTree(directory)
	if result.status != 0 || result.stderr != "" {
		return GitEntries{}, false
	}
	entries, links, complete := workingTreeEntries(result.stdout)
	return GitEntries{Entries: entries, Links: links}, complete
}

// workingTreeEntries parses a listing: untracked records are `? <path>`, tracked ones `<tag> <mode> <object>
// <stage>\t<path>`, and mode 120000 marks a link.
func workingTreeEntries(stdout string) (entries []string, links map[string]bool, complete bool) {
	entries = make([]string, 0, strings.Count(stdout, "\x00"))
	links = map[string]bool{}
	complete = true
	for len(stdout) > 0 {
		record, rest, _ := strings.Cut(stdout, "\x00")
		stdout = rest
		if record == "" {
			continue
		}
		if strings.HasPrefix(record, "? ") {
			if len(record) == 2 {
				complete = false
			}
			entries = append(entries, record[2:])
			continue
		}
		separator := strings.IndexByte(record, '\t')
		if len(record) < 2 || record[1] != ' ' || separator < 0 || separator == len(record)-1 {
			complete = false
		}
		if separator < 0 {
			continue
		}
		name := record[separator+1:]
		entries = append(entries, name)
		if len(record) >= 8 && record[2:8] == "120000" {
			links[name] = true
		}
	}
	return entries, links, complete
}

// readDir is snapshotEntries: a successful read is remembered.
func (tree *WorkingTree) readDir(directory string) ([]dirent, error) {
	key := filepath.Clean(directory)
	tree.mu.Lock()
	known := tree.dirs[key]
	tree.mu.Unlock()
	if known != nil && known.err == nil {
		return known.entries, nil
	}
	entries, err := tree.readDirShared(directory)
	if err != nil {
		return nil, err
	}
	tree.mu.Lock()
	tree.dirs[key] = &dirListing{entries: entries, byName: byName(entries)}
	tree.mu.Unlock()
	return entries, nil
}

func byName(entries []dirent) map[string]kind {
	names := make(map[string]kind, len(entries))
	for _, entry := range entries {
		names[entry.name] = entry.kind
	}
	return names
}

// lstat is snapshotLstat. A regular file or directory its parent's listing already names needs no lstat of its own;
// links, other entries and spellings the listing lacks, such as another case, are lstat'ed.
func (tree *WorkingTree) lstat(path string) (kind, error) {
	path = filepath.Clean(path)
	tree.mu.Lock()
	if known, ok := tree.stats[path]; ok {
		tree.mu.Unlock()
		return known, nil
	}
	if parent := tree.dirs[filepath.Dir(path)]; parent != nil && parent.err == nil {
		if found := parent.byName[filepath.Base(path)]; found == kindFile || found == kindDirectory {
			tree.mu.Unlock()
			return found, nil
		}
	}
	tree.mu.Unlock()
	found, err := lstatKind(path)
	if err != nil {
		return kindMissing, err
	}
	tree.mu.Lock()
	tree.stats[path] = found
	tree.mu.Unlock()
	return found, nil
}

// pathExists is snapshotExists.
func (tree *WorkingTree) pathExists(path string) bool {
	tree.mu.Lock()
	known, ok := tree.exists[path]
	tree.mu.Unlock()
	if ok {
		return known
	}
	found := exists(path)
	tree.mu.Lock()
	tree.exists[path] = found
	tree.mu.Unlock()
	return found
}

// prefetch reads the directories not yet known in parallel, so the lstat of each Git entry is a map lookup.
func (tree *WorkingTree) prefetch(directories []string) {
	tree.mu.Lock()
	pending := directories[:0:0]
	for _, directory := range directories {
		if tree.dirs[directory] == nil {
			pending = append(pending, directory)
		}
	}
	tree.mu.Unlock()
	if len(pending) < 2 {
		return
	}
	read := make([]*dirListing, len(pending))
	workers := min(len(pending), max(4, 2*runtime.GOMAXPROCS(0)))
	var next sync.Mutex
	cursor := 0
	var group parallel.Group
	for range workers {
		group.Go(func() {
			for {
				next.Lock()
				index := cursor
				cursor++
				next.Unlock()
				if index >= len(pending) {
					return
				}
				entries, err := tree.readDirShared(pending[index])
				if err != nil {
					read[index] = &dirListing{err: err}
					continue
				}
				read[index] = &dirListing{entries: entries, byName: byName(entries)}
			}
		})
	}
	group.Wait()
	tree.mu.Lock()
	for index, directory := range pending {
		if tree.dirs[directory] == nil {
			tree.dirs[directory] = read[index]
		}
	}
	tree.mu.Unlock()
}
