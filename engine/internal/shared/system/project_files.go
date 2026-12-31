// The project file inventory. Kept in step with lib/shared/system/project-files.ts, which the Node API uses.
package system

import (
	"cmp"
	"errors"
	"fmt"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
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
	// Files a tool writes, which nobody edits: minified bundles, source maps and Yarn Plug'n'Play's loaders.
	generatedFile  = jsre.MustCompile(`(?:\.min\.(?:[cm]?js|css)|\.map|(?:^|\/)\.pnp\.(?:cjs|js|loader\.mjs))$`, "i")
	notARepository = jsre.MustCompile(`not a git repository`, "i")
)

// DirEntry is the part of `fs.Dirent` the inventory reads.
type DirEntry struct {
	Name           string
	isFile         bool
	isDirectory    bool
	isSymbolicLink bool
}

func (entry DirEntry) IsDirectory() bool { return entry.isDirectory }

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

func listDirectory(fileSystem vfs.FS, directory string) ([]DirEntry, error) {
	if !fileSystem.DirectoryExists(directory) {
		code := rule.FailureNoEntry
		if fileSystem.FileExists(directory) {
			code = rule.FailureNotDirectory
		}
		return nil, newNodeError(code, "scandir", directory)
	}
	entries := direntsOf(fileSystem.GetAccessibleEntries(directory))
	if len(entries) != 0 {
		return entries, nil
	}
	// GetAccessibleEntries hides ReadDir failures. Only probe an apparently empty
	// directory, stopping before descending into any child.
	visitedRoot := false
	err := fileSystem.WalkDir(directory, func(_ string, _ vfs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if visitedRoot {
			return vfs.SkipAll
		}
		visitedRoot = true
		return nil
	})
	return entries, err
}

// ListingFailure is the code of the error that listing an existing directory throws in Node, empty when it can be
// listed. A rule that reads GetAccessibleEntries, which hides the failure, names it in its coverage note.
func ListingFailure(fileSystem vfs.FS, directory string) string {
	_, err := listDirectory(fileSystem, directory)
	// listDirectory makes its own errors for a missing folder, which carry their code.
	var coded codedError
	if errors.As(err, &coded) {
		return coded.Code()
	}
	return rule.FailureCode(err)
}

// ReadChildDirectory: a child can vanish after its parent was listed. Unreadable subtrees must not hide readable
// siblings.
func ReadChildDirectory(fileSystem vfs.FS, directory string, skippedFiles *[]model.SkippedFile) []DirEntry {
	entries, err := readChildDirectory(fileSystem, directory, skippedFiles)
	if err != nil {
		panic(err)
	}
	return entries
}

func readChildDirectory(fileSystem vfs.FS, directory string, skippedFiles *[]model.SkippedFile) ([]DirEntry, error) {
	entries, err := listDirectory(fileSystem, directory)
	if err == nil {
		return entries, nil
	}
	code := rule.FailureCode(err)
	if coded, ok := err.(codedError); ok {
		code = coded.Code()
	}
	switch code {
	case rule.FailureNoEntry, rule.FailureNotDirectory, rule.FailureAccessDenied, rule.FailureNotPermitted:
	default:
		return nil, err
	}
	recordUnreadableDirectory(fileSystem, directory, code, skippedFiles)
	return []DirEntry{}, nil
}

// recordUnreadableDirectory records the directory that an inventory leaves out because of code: in skippedFiles, or for a
// caller without one, where the scan collects its failures.
func recordUnreadableDirectory(fileSystem vfs.FS, directory, code string, skippedFiles *[]model.SkippedFile) {
	directory = nativeNormalize(directory)
	location := jskit.JSONStringify(directory)
	if skippedFiles != nil {
		reason := fmt.Sprintf("Could not list directory (%s)", code)
		recordSkippedFile(fileSystem, skippedFiles, model.SkippedFile{File: directory, Reason: reason}, reason+": "+location)
	} else if reporter, ok := fileSystem.(interface{ RecordDirectoryFailure(string, string) }); ok {
		reporter.RecordDirectoryFailure(directory, code)
	} else if program := rule.ProgramOfFS(fileSystem); program != nil {
		coveragenotes.NoteUnreadable(program, coveragenotes.UnreadableNote{
			Code: code, Location: location, Consequence: "skipped this directory",
		})
	}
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

// ListFiles lists the project's files below `root`, sorted. A nil `IsIgnored` ignores nothing; an error is what the
// TS throws.
func ListFiles(fileSystem vfs.FS, root string, options InventoryOptions) ([]string, error) {
	seen := map[string]bool{}
	files := []string{}
	_, err := visitFiles(fileSystem, root, options,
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

// ListFilesWithoutGit replays fixture inventories without consulting the host checkout.
func ListFilesWithoutGit(fileSystem vfs.FS, root string, options InventoryOptions) ([]string, error) {
	options.listWorkingTree = func(string) GitResult { return missingGit() }
	return ListFiles(fileSystem, root, options)
}

// The TS lists a group of up to 256 siblings at once on Windows (`regularSiblings`) because that can be faster than an
// lstat per file. The result is the same as the per-file lookup, which this port reads from one cached listing per
// directory, so the batch is not ported.

type directoryLookup struct {
	entries    []DirEntry
	caseProbes int
	folded     map[string]int
}

// Match strings.EqualFold, including classes with more than two spellings.
func foldedEntryName(name string) string {
	return strings.Map(func(letter rune) rune {
		for {
			next := unicode.SimpleFold(letter)
			if next <= letter {
				// Keep lowercase ASCII keys unchanged so strings.Map reuses the input.
				if next >= 'A' && next <= 'Z' {
					return next + ('a' - 'A')
				}
				return next
			}
			letter = next
		}
	}, name)
}

func (listing *directoryLookup) entryNamed(name string, caseSensitive bool) (DirEntry, bool) {
	position, found := slices.BinarySearchFunc(listing.entries, name, func(entry DirEntry, name string) int { return jskit.CompareStrings(entry.Name, name) })
	if found {
		return listing.entries[position], true
	}
	if caseSensitive {
		return DirEntry{}, false
	}
	// Exact hits are typical. Don't build a second index for isolated misses.
	const linearCaseProbes = 8
	listing.caseProbes++
	if listing.caseProbes <= linearCaseProbes {
		for _, entry := range listing.entries {
			if strings.EqualFold(entry.Name, name) {
				return entry, true
			}
		}
		return DirEntry{}, false
	}
	if listing.folded == nil {
		listing.folded = make(map[string]int, len(listing.entries))
		// The linear fallback chooses the first match in sorted order.
		for index := len(listing.entries) - 1; index >= 0; index-- {
			listing.folded[foldedEntryName(listing.entries[index].Name)] = index
		}
	}
	position, found = listing.folded[foldedEntryName(name)]
	if !found {
		return DirEntry{}, false
	}
	return listing.entries[position], true
}

// lstatKind is what `fs.lstatSync` tells about a path.
type lstatKind int

const (
	lstatMissing lstatKind = iota
	lstatFile
	lstatDirectory
	lstatSymbolicLink
	lstatOther
)

// UNC shares lose their second leading slash under path.Join. Keep the
// inventory in slash form even when using the native Windows join.
func inventoryPath(parts ...string) string {
	if strings.HasPrefix(parts[0], "//") {
		return virtualPath(filepath.Join(parts...))
	}
	return pathpkg.Join(parts...)
}

func visitFiles(fileSystem vfs.FS, root string, options InventoryOptions, stopAt func(file string) bool) (bool, error) {
	directory := virtualPath(nativeResolve(root))
	exclusions := map[string]bool{}
	exclusionKey := func(relative string) string {
		if fileSystem.UseCaseSensitiveFileNames() {
			return relative
		}
		return foldedEntryName(relative)
	}
	for _, value := range options.Exclude {
		relative := strings.TrimSuffix(pathpkg.Clean(NormalizeSlashes(value)), "/")
		exclusions[exclusionKey(relative)] = true
	}
	excluded := func(relative string) bool {
		return len(exclusions) > 0 && exclusions[exclusionKey(relative)]
	}
	folders := map[string]bool{".": true}
	listings := map[string]*directoryLookup{}
	isIgnored := options.IsIgnored
	if isIgnored == nil {
		isIgnored = func(string, bool) bool { return false }
	}
	coverage := options.Coverage

	// lstat: the kind of one path, read from its parent's listing. A name differing only in case matches on a file
	// system that ignores case.
	lstat := func(absolute string) lstatKind {
		parent := pathpkg.Dir(absolute)
		if strings.HasPrefix(absolute, "//") {
			parent = virtualPath(nativeDirname(absolute))
		}
		entries, listed := listings[parent]
		if !listed {
			entries = &directoryLookup{entries: direntsOf(fileSystem.GetAccessibleEntries(parent))}
			listings[parent] = entries
		}
		entry, found := entries.entryNamed(pathpkg.Base(absolute), fileSystem.UseCaseSensitiveFileNames())
		switch {
		case !found:
			return lstatMissing
		case entry.isSymbolicLink:
			return lstatSymbolicLink
		case entry.isFile:
			return lstatFile
		case entry.isDirectory:
			return lstatDirectory
		}
		return lstatOther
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
			(name == "venv" && pathExists(fileSystem, inventoryPath(directory, relative, "pyvenv.cfg")))
	}

	// Git can still list an indexed child after its parent directory was replaced by a symlink.
	var safeFolder func(relative string) bool
	safeFolder = func(relative string) bool {
		if known, ok := folders[relative]; ok {
			return known
		}
		visible := !ignoredFolder(relative) && !excluded(relative) && safeFolder(pathpkg.Dir(relative))
		stat := lstatMissing
		if visible {
			stat = lstat(inventoryPath(directory, relative))
		}
		noteLink(stat)
		permitted := stat == lstatDirectory
		folders[relative] = permitted
		return permitted
	}
	ignoredPath := func(relative string, subtree bool) bool {
		return excluded(relative) || isIgnored(relative, subtree) || generatedFile.Test(relative)
	}

	var skippedFiles *[]model.SkippedFile
	if coverage != nil {
		skippedFiles = coverage.SkippedFiles
	}
	// Only the root has to be readable.
	readFolder := func(relative string) ([]DirEntry, error) {
		absolute := inventoryPath(directory, relative)
		if relative == "." {
			return listDirectory(fileSystem, absolute)
		}
		return readChildDirectory(fileSystem, absolute, skippedFiles)
	}
	excludedFolder := func(relative string) bool {
		for folder := relative; folder != "."; folder = pathpkg.Dir(folder) {
			if excluded(folder) || ignoredFolder(folder) {
				return true
			}
		}
		return ignoredPath(relative, true)
	}
	// Git lists a folder it cannot open as if it were empty. Reading it records it as a walk does; one that can be read
	// after all still misses what Git left out.
	recordUnopened := func(relative string, unopened []string) error {
		for _, name := range unopened {
			folder := pathpkg.Join(relative, name)
			if excludedFolder(folder) {
				continue
			}
			absolute := inventoryPath(directory, folder)
			if _, err := listDirectory(fileSystem, absolute); err == nil {
				recordUnreadableDirectory(fileSystem, absolute, UnopenedByGit, skippedFiles)
			} else if _, err := readFolder(folder); err != nil {
				return err
			}
		}
		return nil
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
			absolute := inventoryPath(directory, file)
			stat := lstat(absolute)
			noteLink(stat)
			if stat == lstatFile && !ignored && stopAt(file) {
				return true, nil
			}
			if stat == lstatDirectory && safeFolder(file) && pathExists(fileSystem, inventoryPath(absolute, ".git")) {
				stopped, err := scan(file, true)
				if stopped || err != nil {
					return stopped, err
				}
			}
		}
		return false, nil
	}
	scan = func(relative string, probeGit bool) (bool, error) {
		absolute := inventoryPath(directory, relative)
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
				unopened := UnopenedDirectories(result.Stderr, func() string {
					return RunGit(absolute, []string{revParse, "--show-prefix"}).Stdout
				})
				if err := recordUnopened(relative, unopened); err != nil {
					return false, err
				}
				return addGitEntries(relative, ParsedWorkingTree(result.Stdout))
			}
			if ErrorCode(result.Error) != "ENOENT" && !notARepository.Test(result.Stderr) {
				if result.Error != nil {
					return false, result.Error
				}
				return false, fmt.Errorf("Cannot inventory Git working tree %s: %s", absolute, cmp.Or(jskit.Trim(result.Stderr), result.SilentFailure()))
			}
		}
		entries, err := readFolder(relative)
		if err != nil {
			return false, err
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
				stopped, err := scan(file, pathExists(fileSystem, inventoryPath(directory, file, ".git")))
				if stopped || err != nil {
					return stopped, err
				}
			}
		}
		return false, nil
	}
	if excluded(".") {
		return false, nil
	}
	return scan(".", true)
}
