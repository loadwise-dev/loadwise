package rootunused

import (
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// dynamicSite is the `{ file, site }` pair of the TS.
type dynamicSite struct {
	file string
	site model.DynamicLoadSite
	// tool is a load of a tool, which takes what its settings name, so only the folders it names itself say something.
	tool bool
}

func (site *dynamicSite) reason() string {
	place := site.file + ":" + strconv.Itoa(site.site.Line)
	if site.site.UnresolvedPattern != nil {
		return "The pattern `" + *site.site.UnresolvedPattern + "` (" + place + ") could not be matched against project files, so files here may be loaded by it."
	}
	return "A non-literal import or require (" + place + ") can load files here, so this may be loaded dynamically."
}

// anyProjectPath is what a load can name when nothing of its path is known. A load whose folder is known has a path that
// starts with `./`, the root of the project.
const anyProjectPath = "*"

// reachingLoad is a path that a dynamic load can name. The load belongs to a package, unless the path is anchored or it
// can be of any file whatever its package.
type reachingLoad struct {
	path  string
	owner string
	bound bool
	site  *dynamicSite
}

// dynamicReach finds the first dynamic load that can name a file. A load that names no folder gets its paths from its
// own package, from those it depends on, or from those that use it, also through another package. The code at the root serves the whole project.
type dynamicReach struct {
	loads       []reachingLoad
	packages    func() PackageReach
	byPackage   map[string][]reachingLoad
	hasAnyBound bool
}

func newDynamicReach(sites []dynamicSite, places *loadPlaces, packages func() PackageReach) *dynamicReach {
	reach := &dynamicReach{packages: packages, byPackage: map[string][]reachingLoad{}}
	seen := map[reachingLoad]bool{}
	for position := range sites {
		site := &sites[position]
		for _, path := range pathsOf(site.site) {
			path = places.projectPath(path)
			if path == "" || site.tool && !namesFolderPath(path) {
				continue
			}
			load := reachingLoad{path: path}
			load.bound = packages != nil && strings.HasPrefix(path, anyProjectPath) && (site.site.Paths != nil || outsideProduct.MatchString(site.file))
			if load.bound {
				load.owner = packages().PackageOf(site.file)
				load.bound = load.owner != "." || outsideProduct.MatchString(site.file)
			}
			if seen[load] {
				continue
			}
			seen[load] = true
			reach.hasAnyBound = reach.hasAnyBound || load.bound
			load.site = site
			reach.loads = append(reach.loads, load)
		}
	}
	// Nothing after a load that can be of any file is ever the first to reach one.
	if last := slices.IndexFunc(reach.loads, func(load reachingLoad) bool { return !load.bound && load.path == anyProjectPath }); last >= 0 {
		reach.loads = reach.loads[:last+1]
	}
	return reach
}

func pathsOf(site model.DynamicLoadSite) []string {
	switch {
	case site.Absolute:
		return nil
	case site.Paths != nil:
		return site.Paths
	case site.Directory == nil, *site.Directory == ".":
		return []string{anyProjectPath}
	}
	return []string{"./" + *site.Directory + "/*"}
}

// namesFolderPath is whether a path starts with a known folder below the root.
func namesFolderPath(path string) bool {
	return strings.HasPrefix(path, "./") && path != "./"+anyProjectPath
}

func (reach *dynamicReach) of(file string) *dynamicSite {
	spellings := [...]string{"./" + file, "./" + sourceExtension.ReplaceAllString(file, ""), "./" + ModulePath(file)}
	for _, load := range reach.loadsInto(file) {
		if slices.ContainsFunc(spellings[:], func(spelling string) bool { return matchesPath(spelling, load.path) }) {
			return load.site
		}
	}
	return nil
}

// loadsInto are the loads that can reach the package of a file.
func (reach *dynamicReach) loadsInto(file string) []reachingLoad {
	if !reach.hasAnyBound {
		return reach.loads
	}
	packages := reach.packages()
	target := packages.PackageOf(file)
	loads, known := reach.byPackage[target]
	if !known {
		joined := map[string]bool{}
		loads = slices.DeleteFunc(slices.Clone(reach.loads), func(load reachingLoad) bool {
			if !load.bound {
				return false
			}
			related, asked := joined[load.owner]
			if !asked {
				related = packages.Loads(load.owner, target) || packages.Loads(target, load.owner) ||
					packages.Uses != nil && packages.Uses(target, load.owner)
				joined[load.owner] = related
			}
			return !related
		})
		reach.byPackage[target] = loads
	}
	return loads
}

// matchesPath is whether a text has the literal parts of a path in their order. A `*` stands for any text.
func matchesPath(text string, path string) bool {
	start, rest, open := strings.Cut(path, "*")
	if !open {
		return text == path
	}
	text, matches := strings.CutPrefix(text, start)
	for matches {
		var part string
		part, rest, open = strings.Cut(rest, "*")
		if !open {
			return strings.HasSuffix(text, part)
		}
		_, text, matches = strings.Cut(text, part)
	}
	return false
}
