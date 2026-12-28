// Package rootowners decides which scanned config reports each root file, as entryRootOwners of
// lib/performance/analysis/root-owners.ts does for prepareSourceScan in lib/performance/projects.ts: a program job of a
// config keeps only the roots `analyzesRoot(config, file)` accepts. Module and type reference resolution follow
// TypeScript 6 through the tsgo resolver (see resolution.go for where the two differ and how that is bridged).
package rootowners

import (
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// AnalyzesRoot reports whether config analyzes file, both given as the same paths the scan uses. It is safe for
// concurrent use.
type AnalyzesRoot func(config, file string) bool

func analyzesEveryRoot(string, string) bool { return true }

// New is entryRootOwners(entries, parse, canonical, read) with canonical = canonicalFileName(path.resolve(file)).
// parse returns an error where parseProjectConfig throws and a nil result where it returns undefined; read returns
// false where the planner's reader returns undefined. Relative paths resolve against the process working directory,
// like path.resolve.
func New(entries []workspace.ScanEntry, parse func(config string) (*tsconfig.Parsed, error), read func(file string) (string, bool)) AnalyzesRoot {
	plan := newOwners(entries, parse, read)
	if plan == nil {
		return analyzesEveryRoot
	}
	return plan.analyzes
}

// ownedEntry is one scanned config with the root files it lists and the options its program is built with.
type ownedEntry struct {
	config        string
	folder        string
	folderKey     string
	excludedRoots map[string]bool
	fileNames     []string
	options       *tsconfig.Object
}

type rootOwner struct {
	config string
	depth  int
}

// owners is the ownership plan of one scan; nil stands for analyzesEveryRoot.
type owners struct {
	roots    map[string]rootOwner
	paths    map[string]rootPath
	configs  map[string]string
	comparer *environmentComparer
	lock     sync.Mutex
}

// newOwners is entryRootOwners up to the returned function.
//
// Project references visit a config under the scope of the entry that references it, so a scan with references keeps
// analyzing every root. A config that does not parse keeps them too; its visit reports why.
func newOwners(entries []workspace.ScanEntry, parse func(config string) (*tsconfig.Parsed, error), read func(file string) (string, bool)) *owners {
	if len(entries) < 2 {
		return nil
	}
	owned := make([]ownedEntry, 0, len(entries))
	for _, entry := range entries {
		parsed, err := parse(entry.Config)
		if err != nil || parsed == nil || len(parsed.ProjectReferences) > 0 {
			return nil
		}
		scope := entry.Scope
		if scope == "" {
			scope = nativeDirname(entry.Config)
		}
		folder := resolvePath(scope)
		owned = append(owned, ownedEntry{
			config:        entry.Config,
			folder:        folder,
			folderKey:     system.FileKey(folder),
			excludedRoots: entry.ExcludedRoots,
			fileNames:     parsed.FileNames,
			options:       parsed.Options,
		})
	}
	return rootOwners(owned, newSources(read))
}

// rootOwners: monorepo packages often list a sibling package's sources as their own roots (`"include": ["src",
// "../core/src"]`) so their program type-checks against them. The config whose own folder holds a root analyzes it;
// the others still load it for types. A root no config's folder holds is still analyzed by every config that lists
// it. So is a root whose including program types it differently from its owner's (other options, `@types`, module
// mappings or global declarations), as its findings can differ.
func rootOwners(entries []ownedEntry, sources *sources) *owners {
	listed := 0
	for _, entry := range entries {
		listed = max(listed, len(entry.fileNames))
	}
	roots := make(map[string]rootOwner, listed)
	byConfig := map[string]*ownedEntry{}
	configs := map[string]string{}
	paths := make(map[string]rootPath, listed)
	for index := range entries {
		entry := &entries[index]
		config := canonical(entry.config)
		byConfig[config] = entry
		configs[entry.config] = config
		for _, file := range entry.fileNames {
			root, found := paths[file]
			if !found {
				root = newRootPath(file)
				paths[file] = root
			}
			if !keyInsideOrEqual(entry.folderKey, root.fileKey) || entry.excludedRoots[root.fileKey] {
				continue
			}
			key := root.canonical
			// The innermost folder owns the root; between configs of one folder the first one does, as a companion
			// jsconfig only adds what its tsconfig left out.
			if owner, found := roots[key]; !found || len(entry.folder) > owner.depth {
				roots[key] = rootOwner{config: config, depth: len(entry.folder)}
			}
		}
	}
	if len(roots) == 0 {
		return nil
	}
	return &owners{roots: roots, paths: paths, configs: configs, comparer: newEnvironmentComparer(byConfig, sources)}
}

// rootPath holds the spellings of a root file the plan compares, computed once however many configs list it. Parsed
// file names are absolute, so resolving one first does not change its file key.
type rootPath struct {
	fileKey   string
	canonical string
}

func newRootPath(file string) rootPath {
	resolved := resolvePath(file)
	return rootPath{fileKey: system.FileKey(resolved), canonical: canonicalResolved(resolved)}
}

func (plan *owners) analyzes(config, file string) bool {
	key := canonicalIn(plan.paths, file)
	owner, found := plan.roots[key]
	if !found {
		return true
	}
	canonicalConfig, found := plan.configs[config]
	if !found {
		canonicalConfig = canonical(config)
	}
	if owner.config == canonicalConfig {
		return true
	}
	plan.lock.Lock()
	defer plan.lock.Unlock()
	return !plan.comparer.sharesEnvironment(owner.config, canonicalConfig)
}

func canonicalIn(paths map[string]rootPath, file string) string {
	if root, found := paths[file]; found {
		return root.canonical
	}
	return canonical(file)
}
