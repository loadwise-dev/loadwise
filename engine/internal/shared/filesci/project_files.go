package filesci

import (
	"errors"
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// Lists tracked files in Git, plus nonignored untracked files when a changed-file scan requests them.
// Outside Git, the directory walk never opens .env files.
//
// Paths use `/` separators, as the engine's file system does; the TS spells them with the platform's separator.

var skippedDirectories = jskit.NewSet(".git", ".next", ".nuxt", ".turbo", ".venv", "node_modules")

const gitListBuffer = 1 << 28
const gitTimeoutMs = 60_000
const maxGitExclusionBytes = 16 * 1024

// maxSearchPathspecBytes keeps a search of named files within a command line of any system.
const maxSearchPathspecBytes = 16 * 1024

// nothingFoundStatus is what `git grep` exits with when no file matches.
const nothingFoundStatus = 1

var envFileName = jsre.MustCompile(`^\.env(?:\..+)?$`, "i")

func gitOptions() system.GitRunOptions {
	maxBuffer := gitListBuffer
	timeoutMs := gitTimeoutMs
	return system.GitRunOptions{MaxBuffer: &maxBuffer, TimeoutMs: &timeoutMs}
}

func git(directory string, args []string) system.GitResult {
	return system.RunGit(directory, args, gitOptions())
}

func splitNames(directory string, run system.GitResult) []string {
	names := []string{}
	for name := range strings.SplitSeq(run.Stdout, "\x00") {
		if name != "" {
			names = append(names, tspath.GetNormalizedAbsolutePath(name, directory))
		}
	}
	return names
}

func succeeded(run system.GitResult) bool {
	return run.Status != nil && *run.Status == 0
}

// unanswered is the error of a git that was started and did not run to its end. Only a git that answered, or that is
// missing, says that the folder is outside a repository.
func unanswered(run system.GitResult) error {
	if run.NotFound {
		return nil
	}
	if silent := run.SilentFailure(); silent != "" {
		return errors.New(silent)
	}
	return run.Error
}

// Paths are listed relative to `directory`, so they stay in the spelling the caller used for it. Files Git records
// as symbolic links are left out, as the scan skips links on disk, even where the checkout wrote them as plain files.
// ok is false where the TS returns undefined. textFromIndex is that of model.ProjectFiles.
// err is for a git that did not run to its end.
func gitFiles(directory string, pathspec string, includeUntracked bool) (files []string, textFromIndex bool, ok bool, err error) {
	untracked := []string{}
	if includeUntracked {
		untracked = []string{"--others", "--exclude-standard"}
	}
	args := append([]string{"ls-files", "-s", "-v", "-z", "--cached"}, untracked...)
	run := git(directory, append(args, "--", pathspec))
	if !succeeded(run) {
		return nil, false, false, unanswered(run)
	}
	parsed := system.ParsedWorkingTree(run.Stdout)
	files = []string{}
	for _, name := range parsed.Entries {
		if !parsed.Links.Has(name) {
			files = append(files, tspath.GetNormalizedAbsolutePath(name, directory))
		}
	}
	return files, readsTextFromIndex(run.Stdout), true, nil
}

// `ls-files -v` tags a skip-worktree entry S and puts the tag of an assume-unchanged one in lower case.
func readsTextFromIndex(listing string) bool {
	for record := range strings.SplitSeq(listing, "\x00") {
		if record != "" && (record[0] == 'S' || ('a' <= record[0] && record[0] <= 'z')) {
			return true
		}
	}
	return false
}

// The git top-level when it is a different folder than `root`, spelled relative to `root`. The second result is false
// where the TS returns undefined.
func enclosingTopLevel(root string) (string, bool, error) {
	run := git(root, []string{"rev-parse", "--show-cdup"})
	upward := ""
	if succeeded(run) {
		upward = jskit.Trim(run.Stdout)
	}
	if upward == "" {
		return "", false, unanswered(run)
	}
	return tspath.GetNormalizedAbsolutePath(upward, root), true, nil
}

func isSkippedFolder(fileSystem vfs.FS, root string, relativeFolder string) bool {
	return skippedDirectories.Has(path.Base(relativeFolder)) || system.IsBuildOutputFolder(fileSystem, root, relativeFolder)
}

// directoryListing is `fs.readdirSync(directory, { withFileTypes: true })`: one listing in name order, links apart
// from files and folders (a Dirent of a link is neither).
type directoryEntry struct {
	name        string
	isDirectory bool
}

func readDirectory(fileSystem vfs.FS, directory string) []directoryEntry {
	listing := fileSystem.GetAccessibleEntries(directory)
	entries := []directoryEntry{}
	for _, name := range listing.Directories {
		if _, isLink := listing.Symlinks[name]; !isLink {
			entries = append(entries, directoryEntry{name: name, isDirectory: true})
		}
	}
	for _, name := range listing.Files {
		if _, isLink := listing.Symlinks[name]; !isLink {
			entries = append(entries, directoryEntry{name: name})
		}
	}
	jskit.SortStable(entries, func(first, second directoryEntry) int { return jskit.CompareStrings(first.name, second.name) })
	return entries
}

func walk(fileSystem vfs.FS, root string, directory string, files []string, isIgnored model.PathPredicate) []string {
	for _, entry := range readDirectory(fileSystem, directory) {
		absolute := tspath.CombinePaths(directory, entry.name)
		if entry.isDirectory {
			if !(isIgnored != nil && isIgnored(absolute, true)) &&
				!isSkippedFolder(fileSystem, root, system.RelativePosix(root, absolute)) {
				files = walk(fileSystem, root, absolute, files, isIgnored)
			}
		} else if !(isIgnored != nil && isIgnored(absolute, false)) && !IsEnvFileName(entry.name) {
			files = append(files, absolute)
		}
	}
	return files
}

// IsEnvFileName is isEnvFileName.
func IsEnvFileName(name string) bool {
	return envFileName.Test(name)
}

// The first skipped folder holding the file; the file's own name is not a folder. The second result is false where the
// TS returns undefined.
func skippedParent(fileSystem vfs.FS, root string, absolute string) (string, bool) {
	segments := strings.Split(system.RelativePosix(root, absolute), "/")
	segments = segments[:len(segments)-1]
	relative := ""
	for _, segment := range segments {
		if relative != "" {
			relative = relative + "/" + segment
		} else {
			relative = segment
		}
		if isSkippedFolder(fileSystem, root, relative) {
			return tspath.CombinePaths(root, relative), true
		}
	}
	return "", false
}

// canonicalDirectory is canonicalDirectory of the TS: the second result is false where it returns undefined (the
// directory is missing or below a file: ENOENT, ENOTDIR). realpath succeeds on an existing file too, so a file passes.
func canonicalDirectory(fileSystem vfs.FS, directory string) (string, bool) {
	if !fileSystem.DirectoryExists(directory) && !fileSystem.FileExists(directory) {
		return "", false
	}
	return fileSystem.Realpath(directory), true
}

func containsDirectory(fileSystem vfs.FS, root string, directory string) bool {
	return tspath.ContainsPath(root, directory, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: fileSystem.UseCaseSensitiveFileNames()})
}

// ListProjectFiles is listProjectFiles: { files, tracked, topLevelFiles }: files are absolute; tracked says whether
// they come from git; topLevelFiles are the files directly in the git top-level above `root`, which a monorepo keeps
// its Dockerfile and compose files in. The file system is the scan's (the TS uses node:fs); includeUntracked is false
// for the TS default.
func ListProjectFiles(fileSystem vfs.FS, root string, isIgnored model.PathPredicate, includeUntracked bool) model.ProjectFiles {
	files, textFromIndex, listed, err := gitFiles(root, ".", includeUntracked)
	if err != nil {
		return model.ProjectFiles{Failure: err}
	}
	if !listed {
		return model.ProjectFiles{Files: walk(fileSystem, root, root, []string{}, isIgnored), Tracked: false, TopLevelFiles: []string{}}
	}
	top, hasTop, err := enclosingTopLevel(root)
	if err != nil {
		return model.ProjectFiles{Failure: err}
	}
	topLevelFiles := []string{}
	if hasTop {
		listedTop, _, ok, err := gitFiles(top, ":(glob)*", includeUntracked)
		if err != nil {
			return model.ProjectFiles{Failure: err}
		}
		if ok {
			topLevelFiles = listedTop
		}
	}
	exclusions := jskit.NewSet[string]()
	trackedDirectories := jskit.NewMap[string, model.TrackedDirectory]()
	canonicalRoot, hasCanonicalRoot := canonicalDirectory(fileSystem, root)
	resolvedRoot := tspath.GetNormalizedAbsolutePath(root, "")
	if hasCanonicalRoot {
		trackedDirectories.Set(resolvedRoot, model.TrackedDirectory{Path: canonicalRoot})
	}
	unverifiedTrackedFiles := []string{}
	unsafeTrackedDirectories := false
	resolveTrackedParent := func(parent string) model.TrackedDirectory {
		unverified := model.TrackedDirectory{Unverified: true}
		if !hasCanonicalRoot || !containsDirectory(fileSystem, root, parent) {
			return unverified
		}
		canonical, found := canonicalDirectory(fileSystem, parent)
		if !found {
			if system.IsClosedDirectory(parent) {
				return unverified
			}
			return model.TrackedDirectory{Missing: true}
		}
		if !containsDirectory(fileSystem, canonicalRoot, canonical) {
			return unverified
		}
		return model.TrackedDirectory{Path: canonical}
	}
	remainingExclusionBytes := maxGitExclusionBytes
	excludeFromGrep := func(excluded string) bool {
		exclusion := ":(exclude,literal)" + system.RelativePosix(root, excluded)
		if exclusions.Has(exclusion) {
			return true
		}
		bytes := len(exclusion) + 3
		if bytes > remainingExclusionBytes {
			return false
		}
		exclusions.Add(exclusion)
		remainingExclusionBytes -= bytes
		return true
	}
	selectedFiles := []string{}
	for _, file := range files {
		excluded, isExcluded := skippedParent(fileSystem, root, file)
		if !isExcluded && isIgnored != nil && isIgnored(file, false) {
			// Coalesce siblings when the ignore rules exclude the entire folder.
			excluded, isExcluded = outermostIgnored(file, resolvedRoot, isIgnored), true
		}
		// A successful exclusion keeps this path out of grep. If the argument budget is exhausted,
		// grep can still reach it and needs the same parent check as an eligible file.
		if isExcluded && excludeFromGrep(excluded) {
			continue
		}

		parent := tspath.GetDirectoryPath(file)
		if !trackedDirectories.Has(parent) {
			trackedDirectories.Set(parent, resolveTrackedParent(parent))
		}
		canonical, _ := trackedDirectories.Get(parent)
		if canonical.Unverified {
			// Grep can touch unselected index paths too, but coverage concerns only eligible files.
			unsafeTrackedDirectories = true
			if !isExcluded {
				unverifiedTrackedFiles = append(unverifiedTrackedFiles, file)
			}
		}
		if !canonical.Missing && !canonical.Unverified && canonical.Path != "" && !isExcluded {
			selectedFiles = append(selectedFiles, file)
		}
	}
	canonicalTop, hasCanonicalTop := "", false
	if hasTop {
		canonicalTop, hasCanonicalTop = canonicalDirectory(fileSystem, top)
	}
	if hasTop && hasCanonicalTop {
		trackedDirectories.Set(top, model.TrackedDirectory{Path: canonicalTop})
	}
	sharedFiles := []string{}
	if hasTop && hasCanonicalTop {
		for _, file := range topLevelFiles {
			sameDirectory := tspath.ComparePaths(top, tspath.GetDirectoryPath(file), tspath.ComparePathsOptions{UseCaseSensitiveFileNames: fileSystem.UseCaseSensitiveFileNames()}) == 0
			if sameDirectory && !(isIgnored != nil && isIgnored(file, false)) {
				sharedFiles = append(sharedFiles, file)
			}
		}
	}
	return model.ProjectFiles{
		Files:                    selectedFiles,
		Tracked:                  true,
		TopLevelFiles:            sharedFiles,
		TrackedDirectories:       trackedDirectories,
		UnverifiedTrackedFiles:   unverifiedTrackedFiles,
		UnsafeTrackedDirectories: unsafeTrackedDirectories,
		TextFromIndex:            textFromIndex,
		Exclusions:               exclusions,
	}
}

// outermostIgnored is the highest folder below root that the ignore rules exclude along with path, or path itself.
func outermostIgnored(path string, root string, isIgnored model.PathPredicate) string {
	for path != root {
		parent := tspath.GetDirectoryPath(path)
		if parent == path || !isIgnored(parent, true) {
			break
		}
		path = parent
	}
	return path
}

// SearchTrackedText is searchTrackedText: tracked text files that contain one of the token formats, found by git's
// native search (binary files are skipped). Nil is `undefined` (outside git). Of listed, the listing of the root, it
// answers for the Files; git may name others as well.
func SearchTrackedText(fileSystem vfs.FS, root string, pattern string, listed model.ProjectFiles) *jskit.Set[string] {
	search := []string{"grep", "-I", "-l", "-z", "-E", "-e", pattern, "--"}
	exclusions := []string{}
	if listed.Exclusions != nil {
		exclusions = listed.Exclusions.Values()
	}
	everything := slices.Concat(search, []string{"."}, exclusions)
	run := system.RunGitNarrowed(root, everything, gitOptions(), func(ask func(args []string) system.GitResult) system.GitResult {
		pathspecs, narrowed := searchPathspecs(fileSystem, root, pattern, listed)
		switch {
		case !narrowed:
			return ask(everything)
		case len(pathspecs) == 0:
			status := nothingFoundStatus
			return system.GitResult{Status: &status}
		}
		return ask(slices.Concat(search, pathspecs))
	})
	if run.Status != nil && *run.Status == nothingFoundStatus {
		return jskit.NewSet[string]()
	}
	if succeeded(run) {
		return jskit.NewSet(splitNames(root, run)...)
	}
	return nil
}

// searchPathspecs names the listed files a search has to look at; false when it must look at all of them.
func searchPathspecs(fileSystem vfs.FS, root string, pattern string, listed model.ProjectFiles) ([]string, bool) {
	if listed.TextFromIndex {
		return nil, false
	}
	texts, readsRaw := fileSystem.(rawTextFS)
	prefilter := newTextPrefilter(pattern)
	if !readsRaw || prefilter == nil {
		return nil, false
	}
	pathspecs := []string{}
	used := 0
	for _, file := range prefilter.candidates(texts, listed.Files) {
		pathspec := ":(literal)" + system.RelativePosix(root, file)
		if used += len(pathspec) + 3; used > maxSearchPathspecBytes {
			return nil, false
		}
		pathspecs = append(pathspecs, pathspec)
	}
	return pathspecs, true
}
