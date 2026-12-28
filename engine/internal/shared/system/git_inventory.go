// Port of lib/shared/system/git-inventory.ts.
package system

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// repositoryInventory is RepositoryInventory: the sorted entries and links of one listing, and the spelling of each
// directory in it (a nil case, `null`, when two spellings fold to one key).
type repositoryInventory struct {
	entries        []string
	links          []string
	directoryCases map[string]*string
}

var gitLocationOverrides = []string{
	"GIT_DIR",
	"GIT_WORK_TREE",
	"GIT_COMMON_DIR",
	"GIT_INDEX_FILE",
	"GIT_PREFIX",
	"GIT_CEILING_DIRECTORIES",
	"GIT_IMPLICIT_WORK_TREE",
}

const symbolicLinkMode = "120000"

// listWorkingTreeBufferBytes is the `maxBuffer` of the listing: 128 MiB.
const listWorkingTreeBufferBytes = 128 * 1024 * 1024

// ListWorkingTree: `-s -v` gives each tracked entry its mode and tags untracked ones `? `.
func ListWorkingTree(directory string) GitResult {
	maxBuffer := listWorkingTreeBufferBytes
	return RunGit(directory, []string{"ls-files", "-s", "-v", "--cached", "--others", "--exclude-standard", "-z", "--", "."},
		GitRunOptions{MaxBuffer: &maxBuffer})
}

// workingTreeEntries: the paths of a listWorkingTree output, and which of them Git records as symbolic links. A
// checkout without symlink support, such as Windows with core.symlinks=false, writes a link as a small text file
// holding its target, so the recorded mode is what keeps it out of the scan just as a real link is.
func workingTreeEntries(stdout string) (entries []string, links []string) {
	entries, links = []string{}, []string{}
	for record := range strings.SplitSeq(stdout, "\x00") {
		if record == "" {
			continue
		}
		if strings.HasPrefix(record, "? ") {
			entries = append(entries, record[2:])
			continue
		}
		// Tracked: "<tag> <mode> <object> <stage>\t<path>".
		separator := strings.IndexByte(record, '\t')
		if separator < 0 {
			continue
		}
		name := record[separator+1:]
		entries = append(entries, name)
		if jskit.Slice(record, 2, 2+len(symbolicLinkMode)) == symbolicLinkMode {
			links = append(links, name)
		}
	}
	return entries, links
}

// IsClosedDirectory says whether the system refuses to look at a folder Git lists files in. Such a folder is not missing:
// its files are skipped, and the report has to say so.
func IsClosedDirectory(directory string) bool {
	_, err := observed.Stat(directory)
	return errors.Is(err, fs.ErrPermission)
}

// canonicalDirectory is the on-disk spelling of a directory, or ok false (`undefined`) when it resolves elsewhere
// through a link, which keeps its own per-directory listing. A Windows path typed in another case, such as a
// lower-case drive letter, is the same folder.
func canonicalDirectory(fileSystem vfs.FS, directory string) (string, bool) {
	if !fileSystem.DirectoryExists(virtualPath(directory)) {
		// The usual directory-scoped Git call should decide how to handle this path.
		return "", false
	}
	canonical := filepath.FromSlash(fileSystem.Realpath(virtualPath(directory)))
	if FileKey(canonical) == FileKey(directory) {
		return canonical, true
	}
	return "", false
}

// repositoryCandidate is the folder that holds the `.git` marker above `directory`, on the same device, or ok false.
// The device is compared where the platform reports one (not on Windows). A `.git` that is a link ends the search.
func repositoryCandidate(fileSystem vfs.FS, directory string) (string, bool) {
	start := fileSystem.Stat(virtualPath(directory))
	if start == nil {
		// The usual directory-scoped Git call should decide how to handle this path.
		return "", false
	}
	device, hasDevice := deviceOf(start)
	for folder := directory; ; folder = nativeDirname(folder) {
		folderInfo := fileSystem.Stat(virtualPath(folder))
		if folderInfo == nil {
			return "", false
		}
		if folderDevice, known := deviceOf(folderInfo); hasDevice && known && folderDevice != device {
			return "", false
		}
		marker := virtualPath(filepath.Join(folder, ".git"))
		if fileSystem.FileExists(marker) || fileSystem.DirectoryExists(marker) {
			if _, linked := fileSystem.GetAccessibleEntries(virtualPath(folder)).Symlinks[".git"]; linked {
				return "", false
			}
			return folder, true
		}
		if folder == nativeDirname(folder) {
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
		for separator := strings.LastIndexByte(entry, '/'); separator >= 0; separator = lastIndexByteBefore(entry, '/', separator-1) {
			prefix := entry[:separator+1]
			// The sorted entries sharing a directory prefix are contiguous.
			if strings.HasPrefix(previous, prefix) {
				break
			}
			folded := foldedPrefix(prefix)
			if _, seen := cases[folded]; seen {
				cases[folded] = nil
			} else {
				spelled := prefix
				cases[folded] = &spelled
			}
		}
		previous = entry
	}
	return cases
}

// lastIndexByteBefore is `text.lastIndexOf(character, from)`: the last index at or before `from`, -1 when from < 0.
func lastIndexByteBefore(text string, character byte, from int) int {
	if from < 0 {
		return -1
	}
	return strings.LastIndexByte(text[:min(from+1, len(text))], character)
}

func repositoryEntries(root string, scope string, known model.GitEntrySource) *repositoryInventory {
	top := RunGit(scope, []string{"rev-parse", "--show-toplevel"})
	if top.Status == nil || *top.Status != 0 || nativeNormalize(trimLineEnding(top.Stdout)) != root {
		return nil
	}
	if known != nil {
		if listing := known(scope); listing != nil {
			return inventoryOf(listing.Entries, listing.Links.Values())
		}
	}
	result := ListWorkingTree(scope)
	// A warning can mean one directory was unreadable. Keep the original per-directory behavior.
	if result.Status != nil && *result.Status == 0 && result.Stderr == "" && (result.Stdout == "" || strings.HasSuffix(result.Stdout, "\x00")) {
		return inventoryOf(workingTreeEntries(result.Stdout))
	}
	return nil
}

// inventoryOf sorts entries and links in place.
func inventoryOf(entries []string, links []string) *repositoryInventory {
	jskit.SortStrings(entries)
	jskit.SortStrings(links)
	return &repositoryInventory{entries: entries, links: links, directoryCases: directoryCases(entries)}
}

func entriesUnder(entries []string, prefix string) []string {
	first := 0
	end := len(entries)
	for first < end {
		middle := first + (end-first)/2
		if jskit.CompareStrings(entries[middle], prefix) < 0 {
			first = middle + 1
		} else {
			end = middle
		}
	}
	matches := []string{}
	for first < len(entries) && strings.HasPrefix(entries[first], prefix) {
		matches = append(matches, entries[first][len(prefix):])
		first++
	}
	return matches
}

// WorkspaceGitEntries: the raw Git listing is shared only during one discovery. Package-specific excludes, symlink
// checks and nested repository handling still happen after each package's entries are selected. A listing that `known`,
// which may be nil, already has is not made again.
func WorkspaceGitEntries(fileSystem vfs.FS, workspace string, known model.GitEntrySource) model.GitEntrySource {
	scope := nativeResolve(workspace)
	repositories := map[string]*repositoryInventory{}
	return func(absolute string) *model.GitEntries {
		for _, name := range gitLocationOverrides {
			if _, set := os.LookupEnv(name); set {
				return nil
			}
		}
		directory, ok := canonicalDirectory(fileSystem, nativeResolve(absolute))
		if !ok {
			return nil
		}
		root, ok := repositoryCandidate(fileSystem, directory)
		if !ok {
			return nil
		}
		relative := nativeRelative(root, scope)
		scopeInRepository := !nativeIsAbsolute(relative) && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator))
		listingRoot := root
		if scopeInRepository {
			listingRoot = scope
		}
		underListingRoot := nativeRelative(listingRoot, directory)
		if nativeIsAbsolute(underListingRoot) || underListingRoot == ".." || strings.HasPrefix(underListingRoot, ".."+string(os.PathSeparator)) {
			return nil
		}
		inventory, listed := repositories[root]
		if !listed {
			inventory = repositoryEntries(root, listingRoot, known)
			repositories[root] = inventory
		}
		if inventory == nil {
			return nil
		}
		if underListingRoot == "" {
			return &model.GitEntries{Entries: inventory.entries, Links: jskit.NewSet(inventory.links...)}
		}
		prefix := ToPosixPath(underListingRoot) + "/"
		foundCase, hasCase := inventory.directoryCases[foldedPrefix(prefix)]
		// Git may spell a directory differently: old casing after a case-only rename, or another Unicode form.
		if hasCase && (foundCase == nil || *foundCase != prefix) {
			return nil
		}
		return &model.GitEntries{
			Entries: entriesUnder(inventory.entries, prefix),
			Links:   jskit.NewSet(entriesUnder(inventory.links, prefix)...),
		}
	}
}

// ParsedWorkingTree is the entries and links of a ListWorkingTree output.
func ParsedWorkingTree(stdout string) model.GitEntries {
	entries, links := workingTreeEntries(stdout)
	return model.GitEntries{Entries: entries, Links: jskit.NewSet(links...)}
}

// ListNonLinkFiles: tracked and untracked, not ignored, files under a directory without the ones Git records as
// symbolic links, or ok false (`undefined`) when Git cannot list the directory.
func ListNonLinkFiles(directory string) ([]string, bool) {
	result := ListWorkingTree(directory)
	if result.Status == nil || *result.Status != 0 {
		return nil, false
	}
	parsed := ParsedWorkingTree(result.Stdout)
	files := []string{}
	for _, entry := range parsed.Entries {
		if !parsed.Links.Has(entry) {
			files = append(files, entry)
		}
	}
	return files, true
}

// trimLineEnding is `text.replace(/\r?\n$/, "")`.
func trimLineEnding(text string) string {
	if strings.HasSuffix(text, "\r\n") {
		return text[:len(text)-2]
	}
	return strings.TrimSuffix(text, "\n")
}
