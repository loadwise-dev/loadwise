package files

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// listingOverrides are the environment variables that change where Git finds the repository, its index or how it
// reads pathspecs; with any of them set Git lists the folder itself.
var listingOverrides = append([]string{"GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS"}, gitLocationOverrides...)

// Workspace validation and the native listing need the same repository root.
// Share the two parallel Git queries, but validate the root before walking it.
func (tree *WorkingTree) nativeQueries(directory string) (gitResult, gitResult, bool) {
	if tree.GitUntracked {
		return gitResult{}, gitResult{}, false
	}
	for _, name := range listingOverrides {
		if _, set := os.LookupEnv(name); set {
			return gitResult{}, gitResult{}, false
		}
	}
	key := filepath.Clean(directory)
	tree.mu.Lock()
	probe := tree.probes[key]
	if probe == nil {
		probe = sync.OnceValues(func() (gitResult, gitResult) { return queryRepository(directory) })
		tree.probes[key] = probe
	}
	tree.mu.Unlock()
	top, config := probe()
	return top, config, true
}

func queryRepository(directory string) (gitResult, gitResult) {
	var top, config gitResult
	var group parallel.Group
	group.Go(func() {
		top = runGit(directory, []string{"rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir", "--show-prefix"}, defaultGitBuffer)
	})
	group.Go(func() {
		config = runGit(directory, []string{"config", "-z", "--get-regexp", `^(core\.(excludesfile|ignorecase|sparsecheckout|precomposeunicode)|extensions\.objectformat)$`}, defaultGitBuffer)
	})
	group.Wait()
	return top, config
}

func (tree *WorkingTree) matchesRepositoryRoot(root, scope string) bool {
	top, config, available := tree.nativeQueries(scope)
	if available {
		if fields := repositoryFields(top); fields != nil {
			return filepath.Clean(fields[0]) == root
		}
		if top.notFound || errors.Is(top.err, system.ErrGitTimeout) || errors.Is(config.err, system.ErrGitTimeout) {
			return false
		}
	}
	// Explicit Git listings and older Git versions still need a root check.
	top = runGit(scope, []string{"rev-parse", "--show-toplevel"}, defaultGitBuffer)
	return top.status == 0 && filepath.Clean(trimLineEnding(top.stdout)) == root
}

func repositoryFields(top gitResult) []string {
	if top.status != 0 || top.err != nil || top.stderr != "" {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(top.stdout, "\r\n", "\n"), "\n"), "\n")
	if len(lines) != 4 || !filepath.IsAbs(lines[0]) || !filepath.IsAbs(lines[1]) || !filepath.IsAbs(lines[2]) {
		return nil
	}
	return lines
}

// nativeListing is listingArguments' output for directory without running `ls-files`: the index is read from disk and
// the untracked files are found by walking the folder in parallel with Git's exclude rules, where `git ls-files
// --others --exclude-standard` costs seconds in a large Windows checkout. It reports false when Git must list the
// folder itself: on any failure and wherever the walk meets something whose treatment it does not reproduce (links,
// nested repositories, unreadable folders, split or sparse indexes, names Git would compose and unusual exclude
// settings).
func nativeListing(directory string, tree *WorkingTree) (gitResult, bool) {
	top, config, available := tree.nativeQueries(directory)
	if !available {
		return gitResult{}, false
	}
	// A Git that timed out would most likely stall the full listing too; the check already reports itself incomplete.
	for _, query := range []gitResult{top, config} {
		if errors.Is(query.err, system.ErrGitTimeout) {
			return query, true
		}
	}
	if top.status != 0 {
		// Not a repository, or Git is missing: the full listing fails the same way.
		return top, top.notFound || notARepository(top.stderr)
	}
	lines := repositoryFields(top)
	if lines == nil || (config.status != 0 && config.status != 1) || config.stderr != "" {
		return gitResult{}, false
	}
	settings, ok := parseCoreSettings(config.stdout)
	if !ok {
		return gitResult{}, false
	}
	if settings.precompose && !jskit.IsASCII(lines[3]) {
		return gitResult{}, false
	}
	entries, ok := readIndex(filepath.Join(filepath.FromSlash(lines[1]), "index"), settings.hashSize)
	if !ok {
		return gitResult{}, false
	}
	cached := cachedListing(entries, lines[3])
	walk := &othersWalk{
		root:       filepath.Clean(directory),
		prefix:     lines[3],
		ignoreCase: settings.ignoreCase,
		precompose: settings.precompose,
		tree:       tree,
		semaphore:  make(chan struct{}, max(4, 2*runtime.GOMAXPROCS(0))),
	}
	if !walk.indexFrom(entries) {
		return gitResult{}, false
	}
	files, ok := excludeFiles(settings, filepath.FromSlash(lines[2]))
	if !ok {
		return gitResult{}, false
	}
	walk.files = files
	stack, visible, ok := walk.ancestors(filepath.FromSlash(lines[0]))
	if !ok {
		return gitResult{}, false
	}
	if visible {
		walk.folder("", stack)
		walk.group.Wait()
	}
	if walk.unsupported.Load() {
		return gitResult{}, false
	}
	slices.Sort(walk.others)
	var output strings.Builder
	output.Grow(len(cached) + 64*len(walk.others))
	for _, file := range walk.others {
		output.WriteString("? ")
		output.WriteString(file)
		output.WriteByte(0)
	}
	output.WriteString(cached)
	return gitResult{status: 0, stdout: output.String()}, true
}

type coreSettings struct {
	ignoreCase bool
	// precompose is core.precomposeunicode, which Git turns on in every repository made on macOS: it lists names in
	// composed form, however the disk spells them. Only names outside ASCII can differ.
	precompose   bool
	excludesFile string
	hasExcludes  bool
	hashSize     int
}

// parseCoreSettings reads `config -z --get-regexp` output: `key\nvalue` records, the last one winning.
func parseCoreSettings(output string) (coreSettings, bool) {
	settings := coreSettings{hashSize: 20}
	for record := range strings.SplitSeq(output, "\x00") {
		if record == "" {
			continue
		}
		key, value, hasValue := strings.Cut(record, "\n")
		switch strings.ToLower(key) {
		case "core.ignorecase":
			enabled, ok := gitBoolean(value, hasValue)
			if !ok {
				return settings, false
			}
			settings.ignoreCase = enabled
		case "core.sparsecheckout":
			if enabled, ok := gitBoolean(value, hasValue); !ok || enabled {
				return settings, false
			}
		case "core.precomposeunicode":
			enabled, ok := gitBoolean(value, hasValue)
			if !ok {
				return settings, false
			}
			settings.precompose = enabled
		case "core.excludesfile":
			settings.excludesFile, settings.hasExcludes = value, true
		case "extensions.objectformat":
			switch strings.ToLower(value) {
			case "sha1":
				settings.hashSize = 20
			case "sha256":
				settings.hashSize = 32
			default:
				return settings, false
			}
		}
	}
	return settings, true
}

func gitBoolean(value string, hasValue bool) (bool, bool) {
	if !hasValue {
		return true, true
	}
	switch strings.ToLower(value) {
	case "true", "yes", "on", "1":
		return true, true
	case "false", "no", "off", "0", "":
		return false, true
	}
	return false, false
}

// excludeFiles loads core.excludesFile (by default the XDG ignore file) and then info/exclude, in Git's order.
func excludeFiles(settings coreSettings, commonDirectory string) ([]*ignoreList, bool) {
	path := settings.excludesFile
	if !settings.hasExcludes {
		if config := os.Getenv("XDG_CONFIG_HOME"); config != "" {
			path = filepath.Join(config, "git", "ignore")
		} else if home := gitHome(); home != "" {
			path = filepath.Join(home, ".config", "git", "ignore")
		}
	} else if rest, ok := strings.CutPrefix(path, "~/"); ok {
		home := gitHome()
		if home == "" {
			return nil, false
		}
		path = filepath.Join(home, rest)
	} else if path != "" && !filepath.IsAbs(path) {
		return nil, false
	}
	lists := []*ignoreList{}
	for _, file := range []string{path, filepath.Join(commonDirectory, "info", "exclude")} {
		if file == "" {
			continue
		}
		text, err := observed.ReadFile(file)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, false
		}
		lists = append(lists, parseIgnoreFile(string(text), ""))
	}
	return lists, true
}

// gitHome is the home folder Git for Windows and Git elsewhere use.
func gitHome() string {
	if home := os.Getenv("HOME"); home != "" {
		return home
	}
	if runtime.GOOS == "windows" {
		if drive, path := os.Getenv("HOMEDRIVE"), os.Getenv("HOMEPATH"); drive != "" && path != "" {
			if _, err := observed.Stat(drive + path); err == nil {
				return drive + path
			}
		}
		return os.Getenv("USERPROFILE")
	}
	return ""
}

// othersWalk finds the untracked, not ignored files under root, relative to it.
type othersWalk struct {
	root       string
	prefix     string
	ignoreCase bool
	precompose bool
	tree       *WorkingTree
	files      []*ignoreList

	tracked     map[string]bool
	folders     map[string]bool
	gitlinks    map[string]bool
	semaphore   chan struct{}
	group       sync.WaitGroup
	mu          sync.Mutex
	others      []string
	unsupported atomic.Bool
}

// indexFrom reads the tracked paths under root, their folders and the submodules. Paths are folded to lower case
// when Git ignores case, as its name hash does.
func (walk *othersWalk) indexFrom(entries []indexEntry) bool {
	walk.tracked, walk.folders, walk.gitlinks = map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.name, walk.prefix) {
			continue
		}
		// Skip-worktree entries mean a sparse checkout, whose exclude files Git can read from the index.
		if entry.skipWorktree {
			return false
		}
		name := walk.key(entry.name[len(walk.prefix):])
		walk.tracked[name] = true
		if entry.mode == 0o160000 {
			walk.gitlinks[name] = true
		}
		for slash := strings.LastIndexByte(name, '/'); slash > 0; slash = strings.LastIndexByte(name[:slash], '/') {
			if walk.folders[name[:slash]] {
				break
			}
			walk.folders[name[:slash]] = true
		}
	}
	return true
}

func (walk *othersWalk) key(path string) string {
	if walk.ignoreCase {
		return asciiLower(path)
	}
	return path
}

// ancestors loads the exclude files of the folders above root, from the top down, and reports whether root is
// visible: Git lists nothing below an excluded folder.
func (walk *othersWalk) ancestors(top string) (*ignoreStack, bool, bool) {
	var stack *ignoreStack
	folder := ""
	for {
		if folder == walk.prefix {
			return stack, true, true
		}
		list, ok := walk.readIgnore(filepath.Join(top, filepath.FromSlash(folder)), folder)
		if !ok {
			return nil, false, false
		}
		if list != nil {
			stack = &ignoreStack{list: list, parent: stack}
		}
		next, _, _ := strings.Cut(walk.prefix[len(folder):], "/")
		folder += next + "/"
		if excluded(stack, walk.files, strings.TrimSuffix(folder, "/"), true, walk.ignoreCase) {
			return nil, false, true
		}
	}
}

// readIgnore loads directory/.gitignore with patterns based at base; a missing file is no list.
func (walk *othersWalk) readIgnore(directory, base string) (*ignoreList, bool) {
	path := filepath.Join(directory, ".gitignore")
	found, err := lstatKind(path)
	if err != nil {
		return nil, false
	}
	switch found {
	case kindMissing:
		return nil, true
	case kindFile:
		text, err := observed.ReadFile(path)
		if err != nil {
			return nil, false
		}
		return parseIgnoreFile(string(text), base), true
	}
	return nil, false
}

// readFolder lists the folder absolute and loads its .gitignore, with patterns based at base.
func (walk *othersWalk) readFolder(absolute, base string) (entries []dirent, list *ignoreList, ok bool) {
	walk.semaphore <- struct{}{}
	defer func() { <-walk.semaphore }()
	entries, err := walk.tree.readDir(absolute)
	if err != nil {
		return nil, nil, false
	}
	for _, entry := range entries {
		if entry.name == ".gitignore" {
			list, ok = walk.readIgnore(absolute, base)
			return entries, list, ok
		}
	}
	return entries, nil, true
}

// folder walks relative (empty or ending in `/`) under root, then its subfolders concurrently.
func (walk *othersWalk) folder(relative string, stack *ignoreStack) {
	walk.group.Go(func() {
		// Git lists the folder when this walk fails.
		defer func() {
			if recover() != nil {
				walk.unsupported.Store(true)
			}
		}()
		if walk.unsupported.Load() {
			return
		}
		absolute := filepath.Join(walk.root, filepath.FromSlash(relative))
		entries, list, ok := walk.readFolder(absolute, walk.prefix+relative)
		if !ok {
			walk.unsupported.Store(true)
			return
		}
		if list != nil {
			stack = &ignoreStack{list: list, parent: stack}
		}
		found := []string{}
		for _, entry := range entries {
			if equalFold(entry.name, ".git", walk.ignoreCase) {
				continue
			}
			if walk.precompose && !jskit.IsASCII(entry.name) {
				walk.unsupported.Store(true)
				return
			}
			path := relative + entry.name
			key := walk.key(path)
			full := walk.prefix + path
			switch entry.kind {
			case kindFile:
				if !walk.tracked[key] && !excluded(stack, walk.files, full, false, walk.ignoreCase) {
					found = append(found, path)
				}
			case kindDirectory:
				if walk.gitlinks[key] || excluded(stack, walk.files, full, true, walk.ignoreCase) {
					continue
				}
				if !walk.folders[key] && walk.tree.pathExists(filepath.Join(absolute, entry.name, ".git")) {
					walk.unsupported.Store(true)
					return
				}
				walk.folder(path+"/", stack)
			default:
				if !walk.tracked[key] || entry.kind != kindLink {
					walk.unsupported.Store(true)
					return
				}
				if linked, err := observed.Lstat(filepath.Join(absolute, entry.name)); err != nil || linked.Mode()&os.ModeSymlink == 0 {
					walk.unsupported.Store(true)
					return
				}
			}
		}
		if len(found) > 0 {
			walk.mu.Lock()
			walk.others = append(walk.others, found...)
			walk.mu.Unlock()
		}
	})
}
