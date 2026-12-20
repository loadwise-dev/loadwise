// Package files lists a project's files as listFiles and someProjectFile of lib/shared/system/project-files.ts do,
// with the Git listing of lib/shared/system/git-inventory.ts and the probe cache of
// lib/shared/system/probe-snapshot.ts.
//
// Paths are `/`-separated and relative to the listed root. A Git checkout is listed with `git ls-files` (tracked and
// untracked, not ignored files); a folder outside Git is walked, honouring only the built-in ignored folders, the
// exclusions and the IsIgnored callback, never a .gitignore. Links and Windows junctions are never followed.
package files

import (
	"path/filepath"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// SkippedFile is a path the inventory could not read, with the reason Node reports.
type SkippedFile struct {
	File   string `json:"file"`
	Reason string `json:"reason"`
}

// Coverage collects what a listing left out: whether it passed over a link, and the directories it could not read.
// Notes holds the `Note:` lines Node prints to stderr for the skipped directories.
type Coverage struct {
	SkippedLink  bool
	SkippedFiles []SkippedFile
	Notes        []string
}

// Options are the optional arguments of listFiles.
type Options struct {
	// Exclude holds project-relative paths (either slash) whose file or folder is left out. Only exact paths match.
	Exclude []string
	// IsIgnored is asked about files (subtree false) and folders or ignored files' subtrees (subtree true). Nil
	// ignores nothing. It is called in the same order and with the same arguments as Node's callback.
	IsIgnored func(file string, subtree bool) bool
	// Coverage, when set, records links and unreadable directories.
	Coverage *Coverage
	// Git supplies known Git entries for a directory, as a GitEntrySource does. Nil runs `git ls-files`.
	Git GitSource
	// Shared remembers probes and Git listings across calls, as one check's probe snapshot does. Nil uses a fresh
	// cache for this call.
	Shared *WorkingTree
}

// List returns the files below root, relative to it with `/` separators and sorted by UTF-16 code units as
// JavaScript's `<` sorts them. An error is what Node throws: a failed Git listing other than a missing Git or a
// folder outside a repository, an unreadable root, or an unexpected lstat failure.
func List(root string, opts Options) ([]string, error) {
	seen := map[string]struct{}{}
	_, err := newVisitor(root, opts).visit(func(file string) bool {
		seen[file] = struct{}{}
		return false
	})
	if err != nil {
		return nil, err
	}
	files := make([]string, 0, len(seen))
	for file := range seen {
		files = append(files, file)
	}
	slices.SortFunc(files, compareStrings)
	return files, nil
}

// SomeFile reports whether any listed file under root matches, stopping at the first match. Like someProjectFile it
// applies no exclusions and no known Git entries.
func SomeFile(root string, matches func(file string) bool, isIgnored func(file string, subtree bool) bool, coverage *Coverage, shared *WorkingTree) (bool, error) {
	return newVisitor(root, Options{IsIgnored: isIgnored, Coverage: coverage, Shared: shared}).visit(matches)
}

func compareStrings(left, right string) int {
	for index := 0; index < len(left) && index < len(right); index++ {
		if left[index] != right[index] {
			if left[index] < 0x80 && right[index] < 0x80 {
				return int(left[index]) - int(right[index])
			}
			return jskit.CompareStrings(left, right)
		}
	}
	return len(left) - len(right)
}

// nodeJoin is path.join(directory, relative) for an absolute directory: it keeps a trailing separator.
func nodeJoin(directory, relative string) string {
	joined := filepath.Join(directory, relative)
	if relative != "" && relative[len(relative)-1] == '/' && joined[len(joined)-1] != filepath.Separator {
		joined += string(filepath.Separator)
	}
	return joined
}
