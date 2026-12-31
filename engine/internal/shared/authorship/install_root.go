package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// ecosystem says how the files of one language find each other's packages.
type ecosystem struct {
	manifests []string
	// The files that mark the folder of one installation.
	locks []string
	// A build that lists its modules covers everything below its topmost manifest.
	reactor bool
}

var (
	nodeProject   = &ecosystem{manifests: []string{"package.json"}, locks: []string{"package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "pnpm-lock.yaml", "bun.lock", "bun.lockb", "deno.lock"}}
	goProject     = &ecosystem{manifests: []string{"go.mod"}, locks: []string{"go.mod"}}
	rustProject   = &ecosystem{manifests: []string{"Cargo.toml"}, locks: []string{"Cargo.lock"}}
	pythonProject = &ecosystem{manifests: []string{"pyproject.toml", "setup.py", "requirements.txt", "Pipfile"}, locks: []string{"uv.lock", "poetry.lock", "pdm.lock", "Pipfile.lock", "Pipfile", "requirements.txt", "setup.py"}}
	javaProject   = &ecosystem{manifests: []string{"pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts"}, reactor: true}
)

func ecosystemOf(file string) *ecosystem {
	switch strings.ToLower(path.Ext(file)) {
	case ".go":
		return goProject
	case ".rs":
		return rustProject
	case ".py":
		return pythonProject
	case ".java":
		return javaProject
	}
	if isScript(file) {
		return nodeProject
	}
	return nil
}

// A package below such a folder is copied out as the start of somebody's project, so it cannot import its neighbours.
var scaffoldFolder = regexp.MustCompile(`(?i)(?:^|/)(?:templates?|starters?|boilerplates?|scaffolds?)/`)

// A folder with this name at the top of the project exists to be used by the applications beside it.
var commonFolder = regexp.MustCompile(`^(?:shared|common)/`)

// installation says where a file gets its packages from.
type installation struct {
	project *ecosystem
	// The folder of the closest manifest, and the folder whose installation serves the file.
	folder, root string
}

func (copies *Judge) installationOf(file string) installation {
	known, checked := copies.installations[file]
	if !checked {
		project := ecosystemOf(file)
		if project != nil {
			known = installation{project, copies.nearest(path.Dir(file), project.manifests), copies.installRoot(file, project)}
		}
		copies.installations[file] = known
	}
	return known
}

// canShare tells whether two of the places can use one shared function: they belong to one package or one workspace, or
// their packages depend on each other or on the same package of this project. Without a manifest or a lock file nothing separates them.
func (copies *Judge) canShare(sites []site) bool {
	project := copies.installationOf(sites[0].file).project
	folders, roots := make(map[string]bool), make(map[string]bool)
	packages := []*packageManifest{}
	apart := []string{}
	for _, place := range sites {
		installed := copies.installationOf(place.file)
		if project == nil || installed.project != project || folders[installed.folder] {
			return true
		}
		folders[installed.folder] = true
		if copies.isScaffold(installed.folder) {
			continue
		}
		if roots[installed.root] {
			return true
		}
		roots[installed.root] = true
		packages = append(packages, copies.manifestOf(installed.folder, project))
		apart = append(apart, place.file)
	}
	if len(apart) < 2 {
		return false
	}
	return slices.ContainsFunc(apart, copies.reachesOut) || areConnected(packages) || copies.useProjectPackage(packages)
}

// isScaffold excludes a package that the project itself uses, such as the mail texts in packages/templates.
func (copies *Judge) isScaffold(folder string) bool {
	return scaffoldFolder.MatchString(folder+"/") && !copies.isWorkspace(folder) && !copies.isUsedPackage(folder)
}

// isUsedPackage tells whether a package outside the scaffolds depends on the one in folder, and not on a package made from
// it that carries the same name.
func (copies *Judge) isUsedPackage(folder string) bool {
	name := copies.manifestOf(folder, nodeProject).name
	if name == "" {
		return false
	}
	used := false
	for other := range copies.identity().manifests {
		if scaffoldFolder.MatchString(other + "/") {
			continue
		}
		manifest := copies.manifestOf(other, nodeProject)
		if manifest.name == name {
			return false
		}
		used = used || manifest.mentions[name]
	}
	return used
}

// reachesOut recognises a file that its neighbours use, or that uses them, although each installs its own packages.
func (copies *Judge) reachesOut(file string) bool {
	installed := copies.installationOf(file)
	return installed.folder == "" && commonFolder.MatchString(file) || installed.project == nodeProject && copies.importsBeyond(file, installed.root)
}

// importsBeyond recognises plugins and applications that use the files around them although each installs its own packages.
func (copies *Judge) importsBeyond(file, root string) bool {
	if root == "" {
		return false
	}
	known, checked := copies.beyond[file]
	if !checked {
		known = importsOutside(file, root, copies.recentText(file))
		copies.beyond[file] = known
	}
	return known
}

func importsOutside(file, root, text string) bool {
	// Most lines cannot match, and the pattern is slow on a whole file.
	for line := range strings.Lines(text) {
		if !strings.Contains(line, "../") {
			continue
		}
		for _, match := range quotedImport.FindAllStringSubmatch(line, -1) {
			if strings.HasPrefix(match[1], "../") && !strings.HasPrefix(path.Join(path.Dir(file), match[1]), root+"/") {
				return true
			}
		}
	}
	return false
}

// nearest returns the closest folder at or above folder that holds one of names, or "" at the project root.
func (copies *Judge) nearest(folder string, names []string) string {
	for ; folder != "." && folder != "/"; folder = path.Dir(folder) {
		if copies.holdsOne(folder, names) {
			return folder
		}
	}
	return ""
}

func (copies *Judge) holdsOne(folder string, names []string) bool {
	entries := copies.filesIn(folder)
	return slices.ContainsFunc(names, func(name string) bool { return slices.Contains(entries, name) })
}

func (copies *Judge) filesIn(folder string) []string {
	entries, listed := copies.entries[folder]
	if !listed {
		entries = copies.files.GetAccessibleEntries(copies.root + "/" + folder).Files
		copies.entries[folder] = entries
	}
	return entries
}

// installRoot returns the folder whose installation serves file.
func (copies *Judge) installRoot(file string, project *ecosystem) string {
	folder := path.Dir(file)
	if project.reactor {
		return copies.topmost(folder, project.manifests)
	}
	root := copies.nearest(folder, project.locks)
	switch {
	case root == "":
		return ""
	case project == nodeProject && copies.isWorkspace(root), project == goProject && copies.holdsOne(".", []string{"go.work"}):
		// A member of the workspace can keep an outdated lock file of its own.
		return ""
	case project == pythonProject:
		// Tests and tools below a service keep their own requirements and still import the service.
		return copies.topmost(folder, project.locks)
	}
	return root
}

func (copies *Judge) topmost(folder string, names []string) string {
	top := ""
	for ; folder != "." && folder != "/"; folder = path.Dir(folder) {
		if copies.holdsOne(folder, names) {
			top = folder
		}
	}
	if copies.holdsOne(".", names) {
		return ""
	}
	return top
}
