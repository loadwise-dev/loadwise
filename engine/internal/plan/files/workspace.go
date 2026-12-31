package files

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

var gitLocationOverrides = []string{
	"GIT_DIR",
	"GIT_WORK_TREE",
	"GIT_COMMON_DIR",
	"GIT_INDEX_FILE",
	"GIT_PREFIX",
	"GIT_CEILING_DIRECTORIES",
	"GIT_IMPLICIT_WORK_TREE",
}

// repositoryInventory is one repository's listing sorted by UTF-16 code units, with the spelling of each directory
// (nil when two spellings fold to one key).
type repositoryInventory struct {
	entries        []string
	links          []string
	directoryCases map[string]*string
}

// workspaceSource is workspaceGitEntries of git-inventory.ts.
type workspaceSource struct {
	scope        string
	tree         *WorkingTree
	mu           sync.Mutex
	repositories map[string]*repositoryInventory
}

// WorkspaceSource is workspaceGitEntries: one repository-wide listing, made from the workspace folder, answers for
// every package directory inside it. A directory reached through a link, spelled in another case than Git records,
// or outside the listing answers false and is listed on its own. The listing runs through tree, which may be nil.
func WorkspaceSource(workspace string, tree *WorkingTree) GitSource {
	scope, err := filepath.Abs(workspace)
	if err != nil {
		scope = filepath.Clean(workspace)
	}
	if tree == nil {
		tree = NewWorkingTree()
	}
	return &workspaceSource{scope: scope, tree: tree, repositories: map[string]*repositoryInventory{}}
}

func (source *workspaceSource) GitEntries(absolute string) (GitEntries, bool) {
	for _, name := range gitLocationOverrides {
		if _, set := os.LookupEnv(name); set {
			return GitEntries{}, false
		}
	}
	resolved, err := filepath.Abs(absolute)
	if err != nil {
		return GitEntries{}, false
	}
	directory, ok := canonicalDirectory(resolved)
	if !ok {
		return GitEntries{}, false
	}
	root, ok := repositoryCandidate(directory)
	if !ok {
		return GitEntries{}, false
	}
	listingRoot := root
	if !outside(nodeRelative(root, source.scope)) {
		listingRoot = source.scope
	}
	under := nodeRelative(listingRoot, directory)
	if outside(under) {
		return GitEntries{}, false
	}
	inventory := source.repository(root, listingRoot)
	if inventory == nil {
		return GitEntries{}, false
	}
	if under == "" {
		return GitEntries{Entries: inventory.entries, Links: jskit.SetOf(inventory.links...)}, true
	}
	prefix := filepath.ToSlash(under) + "/"
	// Git may spell a directory differently: old casing after a case-only rename, or another Unicode form.
	if found, has := inventory.directoryCases[foldedPrefix(prefix)]; has && (found == nil || *found != prefix) {
		return GitEntries{}, false
	}
	return GitEntries{Entries: entriesUnder(inventory.entries, prefix), Links: jskit.SetOf(entriesUnder(inventory.links, prefix)...)}, true
}

// repository is repositoryEntries, once for each repository. A listing that panics releases the others that wait.
func (source *workspaceSource) repository(root, scope string) *repositoryInventory {
	source.mu.Lock()
	defer source.mu.Unlock()
	inventory, known := source.repositories[root]
	if !known {
		inventory = source.repositoryEntries(root, scope)
		source.repositories[root] = inventory
	}
	return inventory
}

func (source *workspaceSource) repositoryEntries(root, scope string) *repositoryInventory {
	top := runGit(scope, []string{"rev-parse", "--show-toplevel"}, defaultGitBuffer)
	if top.status != 0 || filepath.Clean(trimLineEnding(top.stdout)) != root {
		return nil
	}
	result := source.tree.listWorkingTree(scope)
	// A warning can mean one directory was unreadable. Keep the original per-directory behavior.
	if result.status != 0 || result.stderr != "" || (result.stdout != "" && !strings.HasSuffix(result.stdout, "\x00")) {
		return nil
	}
	entries, linkSet, _ := workingTreeEntries(result.stdout)
	links := []string{}
	for _, name := range entries {
		if linkSet[name] {
			links = append(links, name)
		}
	}
	slices.SortStableFunc(entries, compareStrings)
	slices.SortStableFunc(links, compareStrings)
	return &repositoryInventory{entries: entries, links: links, directoryCases: directoryCases(entries)}
}

// canonicalDirectory is the on-disk spelling of a directory, or false when it resolves elsewhere through a link.
func canonicalDirectory(directory string) (string, bool) {
	canonical, err := realpathNative(directory)
	if err != nil || fileKey(canonical) != fileKey(directory) {
		return "", false
	}
	return canonical, true
}

// repositoryCandidate is the nearest folder on the same device holding a `.git` directory or file; a `.git` link
// ends the search.
func repositoryCandidate(directory string) (string, bool) {
	device, err := deviceOf(directory)
	if err != nil {
		return "", false
	}
	for folder := directory; ; folder = filepath.Dir(folder) {
		if folderDevice, err := deviceOf(folder); err != nil || folderDevice != device {
			return "", false
		}
		marker, err := lstatKind(filepath.Join(folder, ".git"))
		if err != nil {
			return "", false
		}
		if marker != kindMissing {
			return folder, marker == kindDirectory || marker == kindFile
		}
		if folder == filepath.Dir(folder) {
			return "", false
		}
	}
}

// foldedPrefix: macOS filesystem names can be NFD where Git records NFC, so the key ignores both form and case.
func foldedPrefix(prefix string) string {
	return jskit.ToUpperCase(jskit.Normalize(prefix, "NFC"))
}

func directoryCases(entries []string) map[string]*string {
	cases := map[string]*string{}
	previous := ""
	for _, entry := range entries {
		for separator := strings.LastIndexByte(entry, '/'); separator >= 0; separator = strings.LastIndexByte(entry[:separator], '/') {
			prefix := entry[:separator+1]
			// The sorted entries sharing a directory prefix are contiguous.
			if strings.HasPrefix(previous, prefix) {
				break
			}
			folded := foldedPrefix(prefix)
			if _, seen := cases[folded]; seen {
				cases[folded] = nil
			} else {
				cases[folded] = &prefix
			}
		}
		previous = entry
	}
	return cases
}

func entriesUnder(entries []string, prefix string) []string {
	first, end := 0, len(entries)
	for first < end {
		middle := first + (end-first)/2
		if compareStrings(entries[middle], prefix) < 0 {
			first = middle + 1
		} else {
			end = middle
		}
	}
	matches := []string{}
	for ; first < len(entries) && strings.HasPrefix(entries[first], prefix); first++ {
		matches = append(matches, entries[first][len(prefix):])
	}
	return matches
}

// nodeRelative is path.relative for absolute paths: "" for the same path, and the target itself across volumes.
func nodeRelative(from, to string) string {
	relative, err := filepath.Rel(from, to)
	if err != nil {
		return to
	}
	if relative == "." {
		return ""
	}
	return relative
}

// outside reports a path.relative result that leaves its base.
func outside(relative string) bool {
	return filepath.IsAbs(relative) || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func trimLineEnding(text string) string {
	if strings.HasSuffix(text, "\r\n") {
		return text[:len(text)-2]
	}
	return strings.TrimSuffix(text, "\n")
}
