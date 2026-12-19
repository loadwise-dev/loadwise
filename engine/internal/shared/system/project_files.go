// Port of lib/shared/system/project-files.ts.
package system

import (
	"fmt"
	pathpkg "path"
	"strings"

	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

var ignoredFolders = map[string]bool{
	".git":          true,
	".hg":           true,
	".svn":          true,
	"node_modules":  true,
	".next":         true,
	".nuxt":         true,
	".turbo":        true,
	".yarn":         true,
	".cache":        true,
	".worktrees":    true,
	".venv":         true,
	"__pycache__":   true,
	".tox":          true,
	".pytest_cache": true,
}

// jsre rather than RE2: `i` folds case as JavaScript does, without Unicode's `ſ` for `s`.
var (
	minifiedOrMap  = jsre.MustCompile(`(?:\.min\.(?:[cm]?js|css)|\.map)$`, "i")
	notARepository = jsre.MustCompile(`not a git repository`, "i")
)

// DirEntry is the part of `fs.Dirent` the inventory reads.
type DirEntry struct {
	Name           string
	isFile         bool
	isDirectory    bool
	isSymbolicLink bool
}

func (entry DirEntry) IsFile() bool         { return entry.isFile }
func (entry DirEntry) IsDirectory() bool    { return entry.isDirectory }
func (entry DirEntry) IsSymbolicLink() bool { return entry.isSymbolicLink }

// direntsOf lists a directory like `fs.readdirSync(directory, { withFileTypes: true })`, ordered by name. The
// virtual file system lists a link under the kind of its target and names the links separately.
func direntsOf(listing vfs.Entries) []DirEntry {
	entries := make([]DirEntry, 0, len(listing.Files)+len(listing.Directories))
	for _, name := range listing.Files {
		entries = append(entries, DirEntry{Name: name, isFile: true})
	}
	for _, name := range listing.Directories {
		entries = append(entries, DirEntry{Name: name, isDirectory: true})
	}
	for index, entry := range entries {
		if _, linked := listing.Symlinks[entry.Name]; linked {
			entries[index] = DirEntry{Name: entry.Name, isSymbolicLink: true}
		}
	}
	jskit.SortStable(entries, func(left DirEntry, right DirEntry) int { return jskit.CompareStrings(left.Name, right.Name) })
	return entries
}

// recordSkippedFile is recordSkippedFile of lib/shared/reporting/coverage-notes.ts: a skipped file is listed once, with
// its `Note:` line on stderr, which the program's notes carry to Node.
func recordSkippedFile(fileSystem vfs.FS, skippedFiles *[]model.SkippedFile, skipped model.SkippedFile, note string) {
	for _, recorded := range *skippedFiles {
		if recorded == skipped {
			return
		}
	}
	*skippedFiles = append(*skippedFiles, skipped)
	if program := rule.ProgramOfFS(fileSystem); program != nil {
		program.Note("Note: " + note)
	}
}

// noteUnreadable is noteUnreadable of lib/shared/reporting/coverage-notes.ts: a path that is simply absent (ENOENT,
// ENOTDIR) is expected and says nothing. The virtual file system reports no other failure to list a directory, so
// there is never a note to print here.
func noteUnreadable(code string, location string, consequence string) {}

// listingError is what `fs.readdirSync` throws for a path that is not a readable directory: the code and the error.
func listingError(fileSystem vfs.FS, directory string) (string, error) {
	if fileSystem.DirectoryExists(directory) {
		return "", nil
	}
	if fileSystem.FileExists(directory) {
		return "ENOTDIR", newNodeError("ENOTDIR", "scandir", directory)
	}
	return "ENOENT", newNodeError("ENOENT", "scandir", directory)
}

// ReadChildDirectory: a child can vanish after its parent was listed. Unreadable subtrees must not hide readable
// siblings.
func ReadChildDirectory(fileSystem vfs.FS, directory string, skippedFiles *[]model.SkippedFile) []DirEntry {
	code, listFailure := listingError(fileSystem, directory)
	if listFailure != nil {
		location := jskit.JSONStringify(directory)
		if skippedFiles != nil {
			reason := fmt.Sprintf("Could not list directory (%s)", code)
			recordSkippedFile(fileSystem, skippedFiles, model.SkippedFile{File: directory, Reason: reason}, reason+": "+location)
		} else {
			noteUnreadable(code, location, "skipped this directory")
		}
		return []DirEntry{}
	}
	return direntsOf(fileSystem.GetAccessibleEntries(directory))
}

// InventoryCoverage is `InventoryOptions['coverage']`.
type InventoryCoverage struct {
	SkippedLink  bool
	SkippedFiles *[]model.SkippedFile
}

// InventoryOptions is InventoryOptions of project-files.ts. A nil IsIgnored ignores nothing.
type InventoryOptions struct {
	Exclude    []string
	IsIgnored  func(file string, subtree bool) bool
	GitEntries model.GitEntrySource
	Coverage   *InventoryCoverage
	// listWorkingTree is how a directory without known Git entries is listed: ListWorkingTree, unless a test stands in.
	listWorkingTree func(directory string) GitResult
}

// ListFiles lists the project's files below `root`, sorted. A nil `isIgnored` ignores nothing; an error is what the
// TS throws.
func ListFiles(
	fileSystem vfs.FS,
	root string,
	exclude []string,
	isIgnored func(file string, subtree bool) bool,
	gitEntries model.GitEntrySource,
	coverage *InventoryCoverage,
) ([]string, error) {
	seen := map[string]bool{}
	files := []string{}
	_, err := visitFiles(fileSystem, root, InventoryOptions{Exclude: exclude, IsIgnored: isIgnored, GitEntries: gitEntries, Coverage: coverage},
		func(file string) bool {
			if !seen[file] {
				seen[file] = true
				files = append(files, file)
			}
			return false
		})
	if err != nil {
		return nil, err
	}
	jskit.SortStrings(files)
	return files, nil
}

// SomeProjectFile uses the same Git, ignore and link checks for a presence probe, stopping at the first match.
func SomeProjectFile(
	fileSystem vfs.FS,
	root string,
	matches func(file string) bool,
	isIgnored func(file string, subtree bool) bool,
	coverage *InventoryCoverage,
) (bool, error) {
	return visitFiles(fileSystem, root, InventoryOptions{IsIgnored: isIgnored, Coverage: coverage}, matches)
}

// The TS lists a group of up to 256 siblings at once on Windows (`regularSiblings`) because that can be faster than an
// lstat per file. The result is the same as the per-file lookup, which this port reads from one cached listing per
// directory, so the batch is not ported.

// lstatKind is what `fs.lstatSync` tells about a path.
type lstatKind int

const (
	lstatMissing lstatKind = iota
	lstatFile
	lstatDirectory
	lstatSymbolicLink
	lstatOther
)

func visitFiles(fileSystem vfs.FS, root string, options InventoryOptions, stopAt func(file string) bool) (bool, error) {
	directory := virtualPath(nativeResolve(root))
	exclusions := map[string]bool{}
	for _, value := range options.Exclude {
		exclusions[strings.TrimSuffix(pathpkg.Clean(NormalizeSlashes(value)), "/")] = true
	}
	folders := map[string]bool{".": true}
	listings := map[string][]DirEntry{}
	isIgnored := options.IsIgnored
	if isIgnored == nil {
		isIgnored = func(string, bool) bool { return false }
	}
	coverage := options.Coverage

	// lstat: the kind of one path, read from its parent's listing. A name differing only in case matches on a file
	// system that ignores case.
	lstat := func(absolute string) lstatKind {
		parent := pathpkg.Dir(absolute)
		entries, listed := listings[parent]
		if !listed {
			entries = direntsOf(fileSystem.GetAccessibleEntries(parent))
			listings[parent] = entries
		}
		name := pathpkg.Base(absolute)
		for _, caseSensitive := range []bool{true, false} {
			if !caseSensitive && fileSystem.UseCaseSensitiveFileNames() {
				break
			}
			for _, entry := range entries {
				if entry.Name != name && (caseSensitive || !strings.EqualFold(entry.Name, name)) {
					continue
				}
				switch {
				case entry.isSymbolicLink:
					return lstatSymbolicLink
				case entry.isFile:
					return lstatFile
				case entry.isDirectory:
					return lstatDirectory
				}
				return lstatOther
			}
		}
		return lstatMissing
	}
	noteLink := func(kind lstatKind) {
		if coverage != nil && kind == lstatSymbolicLink {
			coverage.SkippedLink = true
		}
	}

	ignoredFolder := func(relative string) bool {
		name := pathpkg.Base(relative)
		return isIgnored(relative, true) ||
			ignoredFolders[name] ||
			IsBuildOutputFolder(fileSystem, directory, relative) ||
			(name == "venv" && pathExists(fileSystem, pathpkg.Join(directory, relative, "pyvenv.cfg")))
	}

	// Git can still list an indexed child after its parent directory was replaced by a symlink.
	var safeFolder func(relative string) bool
	safeFolder = func(relative string) bool {
		if known, ok := folders[relative]; ok {
			return known
		}
		visible := !ignoredFolder(relative) && !exclusions[relative] && safeFolder(pathpkg.Dir(relative))
		stat := lstatMissing
		if visible {
			stat = lstat(pathpkg.Join(directory, relative))
		}
		noteLink(stat)
		permitted := stat == lstatDirectory
		folders[relative] = permitted
		return permitted
	}
	ignoredPath := func(relative string, subtree bool) bool {
		return exclusions[relative] || isIgnored(relative, subtree) || minifiedOrMap.Test(relative)
	}

	var scan func(relative string, probeGit bool) (bool, error)
	addGitEntries := func(relative string, known model.GitEntries) (bool, error) {
		for _, name := range known.Entries {
			if name == "" {
				continue
			}
			file := pathpkg.Join(relative, name)
			ignored := ignoredPath(file, false)
			parent := pathpkg.Dir(file)
			if (ignored && ignoredPath(file, true)) || !safeFolder(parent) {
				continue
			}
			// A link Git records is skipped like one on disk, even where the checkout wrote it as a plain file.
			if known.Links.Has(name) {
				if coverage != nil {
					coverage.SkippedLink = true
				}
				continue
			}
			absolute := pathpkg.Join(directory, file)
			stat := lstat(absolute)
			noteLink(stat)
			if stat == lstatFile && !ignored && stopAt(file) {
				return true, nil
			}
			if stat == lstatDirectory && safeFolder(file) && pathExists(fileSystem, pathpkg.Join(absolute, ".git")) {
				stopped, err := scan(file, true)
				if stopped || err != nil {
					return stopped, err
				}
			}
		}
		return false, nil
	}
	scan = func(relative string, probeGit bool) (bool, error) {
		absolute := pathpkg.Join(directory, relative)
		if probeGit {
			if options.GitEntries != nil {
				if known := options.GitEntries(absolute); known != nil {
					return addGitEntries(relative, *known)
				}
			}
			listWorkingTree := options.listWorkingTree
			if listWorkingTree == nil {
				listWorkingTree = ListWorkingTree
			}
			result := listWorkingTree(absolute)
			if result.Status != nil && *result.Status == 0 {
				return addGitEntries(relative, ParsedWorkingTree(result.Stdout))
			}
			if ErrorCode(result.Error) != "ENOENT" && !notARepository.Test(result.Stderr) {
				if result.Error != nil {
					return false, result.Error
				}
				return false, fmt.Errorf("Cannot inventory Git working tree %s: %s", absolute, jskit.Trim(result.Stderr))
			}
		}
		var entries []DirEntry
		if relative == "." {
			if _, listFailure := listingError(fileSystem, absolute); listFailure != nil {
				return false, listFailure
			}
			entries = direntsOf(fileSystem.GetAccessibleEntries(absolute))
		} else {
			var skippedFiles *[]model.SkippedFile
			if coverage != nil {
				skippedFiles = coverage.SkippedFiles
			}
			entries = ReadChildDirectory(fileSystem, absolute, skippedFiles)
		}
		for _, entry := range entries {
			file := pathpkg.Join(relative, entry.Name)
			if ignoredPath(file, entry.isDirectory) {
				continue
			}
			if entry.isSymbolicLink && !ignoredFolder(file) {
				noteLink(lstatSymbolicLink)
			}
			if entry.isFile && stopAt(file) {
				return true, nil
			}
			if entry.isDirectory && !ignoredFolder(file) {
				stopped, err := scan(file, pathExists(fileSystem, pathpkg.Join(directory, file, ".git")))
				if stopped || err != nil {
					return stopped, err
				}
			}
		}
		return false, nil
	}
	if exclusions["."] {
		return false, nil
	}
	return scan(".", true)
}
