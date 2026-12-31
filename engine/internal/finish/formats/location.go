package formats

import (
	"errors"
	iofs "io/fs"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// findingLevel is the SARIF-style level of a finding: error, warning or note.
func (r *renderer) findingLevel(pillar string, finding *jsv.Object) string {
	switch finding.Get("level") {
	case "warn":
		return "warning"
	case "error":
		return "error"
	}
	if ruleID, ok := finding.Get("ruleId").(string); ok && r.tables.isContractRule(pillar, ruleID) {
		return "error"
	}
	if jsv.Truthy(finding.Get("contextualReason")) {
		return "note"
	}
	return "warning"
}

// findRepositoryRoot is the nearest directory at or above start holding .git, or fallback resolved.
func (r *renderer) findRepositoryRoot(start string) string {
	if root, ok := r.roots[start]; ok {
		return root
	}
	root := ""
	for directory := r.resolve(start); ; directory = r.path.Dirname(directory) {
		if r.fs.Exists(r.path.Join(directory, ".git")) {
			root = directory
			break
		}
		if r.path.Dirname(directory) == directory {
			root = r.resolve(start)
			break
		}
	}
	r.roots[start] = root
	return root
}

// realTarget is the real path of filename, also when it or its parents do not exist yet (lib/shared/system/
// real-target.ts). File system errors other than a missing path are thrown.
func (r *renderer) realTarget(filename string, depth int) string {
	if depth > 40 {
		throw(errors.New("Too many levels of symbolic links"))
	}
	real, err := r.fs.Realpath(filename)
	if err == nil {
		return real
	}
	if !errors.Is(err, iofs.ErrNotExist) {
		throw(err)
	}
	root := r.path.Root(filename)
	for len(filename) > len(root) && (strings.HasSuffix(filename, r.path.Sep()) || strings.HasSuffix(filename, "/")) {
		filename = filename[:len(filename)-1]
	}
	if r.path.Dirname(filename) == filename {
		throw(err)
	}
	parent := r.realTarget(r.path.Dirname(filename), depth)
	target, isLink, err := r.fs.Readlink(filename)
	if err != nil {
		throw(err)
	}
	if isLink {
		return r.realTarget(r.resolve(parent, target), depth+1)
	}
	return r.path.Join(parent, r.path.Basename(filename))
}

// repositoryPath maps a finding's file to a path relative to the repository root (the JavaScript RepositoryPath).
type repositoryPath struct {
	r           *renderer
	findingRoot string
	repository  string
	resolved    map[string]string
}

// repositoryPathFor resolves both the repository and each file to real paths, so a checker that reports from a
// resolved directory and a repository found through a symlinked parent still agree.
func (r *renderer) repositoryPathFor(findingRoot string, repositoryDirectory string) *repositoryPath {
	if repositoryDirectory == "" {
		repositoryDirectory = findingRoot
	}
	key := [2]string{findingRoot, repositoryDirectory}
	if known, ok := r.repositories[key]; ok {
		return known
	}
	lookup := &repositoryPath{
		r:           r,
		findingRoot: findingRoot,
		repository:  r.realTarget(r.findRepositoryRoot(repositoryDirectory), 0),
		resolved:    map[string]string{},
	}
	r.repositories[key] = lookup
	return lookup
}

func (p *repositoryPath) relativeTo(target string) string {
	return strings.Join(strings.Split(p.r.relative(p.repository, target), p.r.path.Sep()), "/")
}

// of is repositoryPath(file): the real path of file, resolved against the finding root, relative to the repository.
func (p *repositoryPath) of(file string) string {
	if relative, ok := p.resolved[file]; ok {
		return relative
	}
	relative := p.relativeTo(p.r.realTarget(p.r.resolve(p.findingRoot, file), 0))
	p.resolved[file] = relative
	return relative
}

// canonical is repositoryPath(file, 'canonical') for a file that is already a real path.
func (p *repositoryPath) canonical(file string) string {
	return p.relativeTo(file)
}

var otherRoot = regexp.MustCompile(`^(?:[A-Za-z]:)?/`)

// localPath keeps a repository-relative path that names a place inside the repository.
func localPath(relative string) (string, bool) {
	if relative != "" && relative != ".." && !strings.HasPrefix(relative, "../") && !otherRoot.MatchString(relative) {
		return relative, true
	}
	return "", false
}

// repositoryFilePath is the repository-relative path of a finding's file; false for a file-less finding, a file outside
// the repository or one that cannot be resolved.
func (p *repositoryPath) filePath(file jsv.Value) (string, bool) {
	if !jsv.Truthy(file) {
		return "", false
	}
	name, ok := file.(string)
	if !ok {
		return "", false
	}
	var relative string
	if try(func() { relative = p.of(name) }) {
		return "", false
	}
	return localPath(relative)
}

// findingFile is where a format places a finding: its own file, or line 1 of a fallback project file.
type findingFile struct {
	path     string
	fallback bool
}

type findingFileKey struct {
	repository *repositoryPath
	scanRoot   string
}

type findingFileLookup struct {
	r              *renderer
	repository     *repositoryPath
	scanRoot       string
	fallbackLooked bool
	fallbackPath   string
	fallbackFound  bool
}

// findingFileFor is the lookup of a report's finding files; the fallback file is looked up once, when needed.
func (r *renderer) findingFileFor(repository *repositoryPath, scanRoot string) *findingFileLookup {
	key := findingFileKey{repository, scanRoot}
	if known, ok := r.findingFiles[key]; ok {
		return known
	}
	lookup := &findingFileLookup{r: r, repository: repository, scanRoot: scanRoot}
	r.findingFiles[key] = lookup
	return lookup
}

func (r *renderer) entryFindingFile(entry Entry) *findingFileLookup {
	return r.findingFileFor(r.repositoryPathFor(entry.Root, entry.RepositoryDirectory), entry.repositoryDirectory())
}

// find places a finding's file; false when there is neither the file nor a fallback.
func (l *findingFileLookup) find(file jsv.Value) (findingFile, bool) {
	if local, ok := l.repository.filePath(file); ok {
		return findingFile{path: local}, true
	}
	if !l.fallbackLooked {
		l.fallbackLooked = true
		l.fallbackPath, l.fallbackFound = l.r.fallbackFilePath(l.repository, l.r.resolve(l.scanRoot))
	}
	if !l.fallbackFound {
		return findingFile{}, false
	}
	return findingFile{path: l.fallbackPath, fallback: true}, true
}

// fallbackFilePath is the scanned project's manifest or Loadwise config, then the repository's package.json.
func (r *renderer) fallbackFilePath(repository *repositoryPath, scanRoot string) (string, bool) {
	candidates := make([]string, 0, len(r.tables.ScanRootFallbackFiles)+1)
	for _, name := range r.tables.ScanRootFallbackFiles {
		candidates = append(candidates, r.path.Join(scanRoot, name))
	}
	candidates = append(candidates, r.path.Join(r.findRepositoryRoot(scanRoot), "package.json"))
	for _, candidate := range candidates {
		if !r.fs.IsFile(candidate) {
			continue
		}
		if relative, ok := repository.filePath(candidate); ok {
			return relative, true
		}
	}
	return "", false
}
