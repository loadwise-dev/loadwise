package files

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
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

// buildOutputNames and manifests are build-output.ts: these folders are output only at the root or beside a manifest.
var (
	buildOutputNames = map[string]bool{"build": true, "coverage": true, "dist": true, "target": true, "vendor": true}
	manifests        = []string{"package.json", "Cargo.toml", "pom.xml", "build.gradle", "build.gradle.kts", "composer.json", "go.mod"}
)

// visitor is visitFiles: the order of every probe and IsIgnored call follows the TypeScript.
type visitor struct {
	directory  string
	exclusions map[string]bool
	isIgnored  func(file string, subtree bool) bool
	git        GitSource
	coverage   *Coverage
	tree       *WorkingTree
	folders    map[string]bool
	// unopened are the absolute folders Git could not open.
	unopened []string
	stopAt   func(file string) bool
}

func newVisitor(root string, opts Options) *visitor {
	directory, err := filepath.Abs(root)
	if err != nil {
		directory = filepath.Clean(root)
	}
	exclusions := make(map[string]bool, len(opts.Exclude))
	for _, value := range opts.Exclude {
		exclusions[fileKey(normalizeExclusion(value))] = true
	}
	isIgnored := opts.IsIgnored
	if isIgnored == nil {
		isIgnored = func(string, bool) bool { return false }
	}
	tree := opts.Shared
	if tree == nil {
		tree = NewWorkingTree()
	}
	return &visitor{
		directory:  directory,
		exclusions: exclusions,
		isIgnored:  isIgnored,
		git:        opts.Git,
		coverage:   opts.Coverage,
		tree:       tree,
		folders:    map[string]bool{".": true},
	}
}

func (visitor *visitor) visit(stopAt func(file string) bool) (bool, error) {
	visitor.stopAt = stopAt
	if visitor.excluded(".") {
		return false, nil
	}
	return visitor.scan(".", true)
}

func (visitor *visitor) noteLink(found kind, relative string) {
	if visitor.coverage != nil && found == kindLink {
		visitor.coverage.SkippedLink = true
		visitor.coverage.Links = append(visitor.coverage.Links, relative)
	}
}

func (visitor *visitor) ignoredFolder(relative string) bool {
	name := nodepath.Posix.Basename(relative)
	return visitor.isIgnored(relative, true) ||
		ignoredFolders[name] ||
		visitor.buildOutputFolder(relative) ||
		(name == "venv" && visitor.tree.pathExists(filepath.Join(visitor.directory, relative, "pyvenv.cfg")))
}

func (visitor *visitor) buildOutputFolder(relative string) bool {
	if !buildOutputNames[nodepath.Posix.Basename(relative)] {
		return false
	}
	parent := nodepath.Posix.Dirname(relative)
	if parent == "." {
		return true
	}
	for _, manifest := range manifests {
		if visitor.tree.pathExists(filepath.Join(visitor.directory, parent, manifest)) {
			return true
		}
	}
	return false
}

// Git can append a slash to a nested repository. Preserve the original spelling for callbacks and reports.
func (visitor *visitor) excluded(relative string) bool {
	return len(visitor.exclusions) > 0 && visitor.exclusions[fileKey(strings.TrimSuffix(relative, "/"))]
}

// safeFolder: Git can still list an indexed child after its parent directory was replaced by a symlink.
func (visitor *visitor) safeFolder(relative string) (bool, error) {
	if known, ok := visitor.folders[relative]; ok {
		return known, nil
	}
	visible := !visitor.ignoredFolder(relative) && !visitor.excluded(relative)
	if visible {
		parent, err := visitor.safeFolder(nodepath.Posix.Dirname(relative))
		if err != nil {
			return false, err
		}
		visible = parent
	}
	found := kindMissing
	if visible {
		var err error
		if found, err = visitor.lstat(filepath.Join(visitor.directory, relative)); err != nil {
			return false, err
		}
	}
	visitor.noteLink(found, relative)
	permitted := found == kindDirectory
	visitor.folders[relative] = permitted
	return permitted, nil
}

func (visitor *visitor) ignoredPath(relative string, subtree bool) bool {
	return visitor.excluded(relative) || visitor.isIgnored(relative, subtree) || generatedFile(relative)
}

func (visitor *visitor) addGitEntries(relative string, known GitEntries) (bool, error) {
	visitor.prefetch(relative, known.Entries)
	for _, name := range known.Entries {
		if name == "" {
			continue
		}
		file := posixJoin(relative, name)
		if !liesBelow(relative, file) {
			continue
		}
		ignored := visitor.ignoredPath(file, false)
		if ignored && visitor.ignoredPath(file, true) {
			continue
		}
		if safe, err := visitor.safeFolder(nodepath.Posix.Dirname(file)); err != nil || !safe {
			if err != nil {
				return false, err
			}
			continue
		}
		// A link Git records is skipped like one on disk, even where the checkout wrote it as a plain file.
		if known.Links[name] {
			visitor.noteLink(kindLink, file)
			continue
		}
		absolute := filepath.Join(visitor.directory, file)
		found, err := visitor.lstat(absolute)
		if err != nil {
			return false, err
		}
		visitor.noteLink(found, file)
		if found == kindFile && !ignored && !IsAppleDouble(filepath.Join(visitor.directory, file)) && visitor.stopAt(file) {
			return true, nil
		}
		if found != kindDirectory {
			continue
		}
		safe, err := visitor.safeFolder(file)
		if err != nil {
			return false, err
		}
		if safe && visitor.tree.pathExists(filepath.Join(absolute, ".git")) {
			if stopped, err := visitor.scan(file, true); stopped || err != nil {
				return stopped, err
			}
		}
	}
	return false, nil
}

// liesBelow is false for the folder itself and for anything outside it. Git prints such names from a damaged index, and
// following one would list the same folders forever.
func liesBelow(folder, file string) bool {
	file = strings.TrimSuffix(file, "/")
	if folder == "." {
		return file != "." && file != ".." && !strings.HasPrefix(file, "../")
	}
	return strings.HasPrefix(file, strings.TrimSuffix(folder, "/")+"/")
}

// prefetch reads every folder holding an entry, and their ancestors, before the entries are checked one by one.
func (visitor *visitor) prefetch(relative string, entries []string) {
	folders := map[string]bool{}
	directories := []string{}
	for _, name := range entries {
		if name == "" {
			continue
		}
		for folder := nodepath.Posix.Dirname(posixJoin(relative, name)); !folders[folder]; folder = nodepath.Posix.Dirname(folder) {
			folders[folder] = true
			directories = append(directories, filepath.Join(visitor.directory, folder))
			if folder == "." || folder == "/" {
				break
			}
		}
	}
	visitor.tree.prefetch(directories)
}

func (visitor *visitor) scan(relative string, probeGit bool) (bool, error) {
	absolute := nodeJoin(visitor.directory, relative)
	if probeGit {
		if visitor.git != nil {
			if known, ok := visitor.git.GitEntries(absolute); ok {
				return visitor.addGitEntries(relative, known)
			}
		}
		result := visitor.tree.listWorkingTree(absolute)
		if result.status == 0 {
			if err := visitor.recordUnopened(relative, result.unopened); err != nil {
				return false, err
			}
			entries, links, _ := workingTreeEntries(result.stdout)
			return visitor.addGitEntries(relative, GitEntries{Entries: entries, Links: links})
		}
		if !result.notFound && !notARepository(result.stderr) {
			if result.err != nil {
				return false, result.err
			}
			reason := cmp.Or(strings.TrimSpace(result.stderr), system.SilentFailure(result.status, result.stderr))
			return false, fmt.Errorf("Cannot inventory Git working tree %s: %s", absolute, reason)
		}
	}
	entries, err := visitor.readFolder(relative)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		file := posixJoin(relative, entry.name)
		if visitor.ignoredPath(file, entry.kind == kindDirectory) {
			continue
		}
		if entry.kind == kindLink && !visitor.ignoredFolder(file) {
			visitor.noteLink(kindLink, file)
		}
		if entry.kind == kindFile && !IsAppleDouble(filepath.Join(visitor.directory, file)) && visitor.stopAt(file) {
			return true, nil
		}
		if entry.kind == kindDirectory && !visitor.ignoredFolder(file) {
			nested := visitor.tree.pathExists(filepath.Join(visitor.directory, file, ".git"))
			if stopped, err := visitor.scan(file, nested); stopped || err != nil {
				return stopped, err
			}
		}
	}
	return false, nil
}

// recordUnopened reads the visible folders that Git listed as empty because it could not open them, so that they are
// recorded as a walk records them.
func (visitor *visitor) recordUnopened(relative string, unopened []string) error {
	for _, name := range unopened {
		folder := posixJoin(relative, name)
		if visitor.excludedFolder(folder) {
			continue
		}
		absolute := filepath.Join(visitor.directory, folder)
		visitor.unopened = append(visitor.unopened, absolute)
		// A folder that can be read after all still misses what Git left out.
		if _, err := visitor.tree.readDir(absolute); err == nil {
			visitor.recordUnreadable(absolute, system.UnopenedByGit)
		} else if _, err := visitor.readFolder(folder); err != nil {
			return err
		}
	}
	return nil
}

func (visitor *visitor) excludedFolder(relative string) bool {
	for folder := relative; folder != "."; folder = nodepath.Posix.Dirname(folder) {
		if visitor.excluded(folder) || visitor.ignoredFolder(folder) {
			return true
		}
	}
	return visitor.ignoredPath(relative, true)
}

// lstat is the tree's lstat, where a tracked file that is out of reach in a folder already recorded as unreadable is
// missing. Elsewhere it is an error.
func (visitor *visitor) lstat(path string) (kind, error) {
	found, err := visitor.tree.lstat(path)
	if err != nil && errors.Is(err, fs.ErrPermission) && slices.ContainsFunc(visitor.unopened, func(folder string) bool {
		return system.IsPathInsideOrEqual(folder, path)
	}) {
		return kindMissing, nil
	}
	return found, err
}

// readFolder reads a folder of the inventory; only the root has to be readable.
func (visitor *visitor) readFolder(relative string) ([]dirent, error) {
	absolute := nodeJoin(visitor.directory, relative)
	if relative == "." {
		return visitor.tree.readDir(absolute)
	}
	return visitor.readChildDirectory(absolute)
}

// readChildDirectory: a child can vanish after its parent was listed. Unreadable subtrees must not hide readable
// siblings.
func (visitor *visitor) readChildDirectory(directory string) ([]dirent, error) {
	entries, err := visitor.tree.readDir(directory)
	if err == nil {
		return entries, nil
	}
	code := codeOf(err)
	if code != "ENOENT" && code != "ENOTDIR" && code != "EACCES" && code != "EPERM" {
		return nil, err
	}
	visitor.recordUnreadable(directory, code)
	return nil, nil
}

// recordUnreadable records a directory the listing leaves out because of code, once.
func (visitor *visitor) recordUnreadable(directory, code string) {
	skipped := SkippedFile{File: directory, Reason: "Could not list directory (" + code + ")"}
	if visitor.coverage != nil && !slices.Contains(visitor.coverage.SkippedFiles, skipped) {
		visitor.coverage.SkippedFiles = append(visitor.coverage.SkippedFiles, skipped)
	}
}
