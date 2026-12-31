package workspace

import (
	"path"
	"slices"
	"strings"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

var localeCollator = collate.New(language.Und)

// sortLocale orders strings as `left.localeCompare(right)` does.
func sortLocale(values []string) {
	slices.SortStableFunc(values, localeCollator.CompareString)
}

var (
	buildOutputNames = map[string]bool{"build": true, "coverage": true, "dist": true, "target": true, "vendor": true}
	buildManifests   = []string{"package.json", "Cargo.toml", "pom.xml", "build.gradle", "build.gradle.kts", "composer.json", "go.mod"}
)

// isBuildOutputFolder says whether a folder holds build output; `relative` is the folder's `/`-separated path from `root`.
func (p *planner) isBuildOutputFolder(root string, relative string) bool {
	if !buildOutputNames[path.Base(relative)] {
		return false
	}
	parent := path.Dir(relative)
	if parent == "." {
		return true
	}
	for _, manifest := range buildManifests {
		if p.fs.exists(joinPath(root, parent, manifest)) {
			return true
		}
	}
	return false
}

func (p *planner) projectConfigFile(directory string) string {
	for _, name := range []string{"loadwise.config.json", "loadwise.config.jsonc"} {
		if candidate := joinPath(directory, name); p.fs.isFile(candidate) {
			return candidate
		}
	}
	return ""
}

func (p *planner) lstatProjectConfig(directory string) string {
	config := p.projectConfig(directory, nil)
	if config != "" && p.fs.lstatIsFile(config) {
		return config
	}
	return ""
}

type projectGroup struct {
	parent   string
	projects []Package
}

func (p *planner) conventionalProjectGroups(root string) []projectGroup {
	if p.projectConfig(root, nil) != "" || p.projectConfigFile(root) != "" {
		return nil
	}
	if p.fs.hasWorkspaceDeclaration(root) || p.coveringConfig(root) != "" {
		return nil
	}
	groups := []projectGroup{}
	for _, group := range []string{"apps", "services"} {
		parent := joinPath(root, group)
		if !p.fs.lstatIsDirectory(parent) {
			continue
		}
		projects := []Package{}
		for _, name := range p.subdirectories(parent, true) {
			if p.isBuildOutputFolder(parent, name) {
				continue
			}
			directory := joinPath(parent, name)
			if config := p.lstatProjectConfig(directory); config != "" {
				projects = append(projects, Package{Directory{group + "/" + name, directory}, config})
			}
		}
		if len(projects) > 0 {
			groups = append(groups, projectGroup{parent, projects})
		}
	}
	return groups
}

func (p *planner) groupedProjects(root string, list inventory) []Package {
	result := []Package{}
	for _, group := range p.conventionalProjectGroups(root) {
		parent, projects := group.parent, group.projects
		visible := map[string]bool{}
		for _, file := range list(parent, nil) {
			if isCheckedSource(file) {
				visible[strings.Split(file, "/")[0]] = true
			}
		}
		kept := []Package{}
		for _, project := range projects {
			if visible[baseName(project.Directory.Directory)] {
				kept = append(kept, project)
			}
		}
		slices.SortStableFunc(kept, func(left, right Package) int {
			return localeCollator.CompareString(left.Name, right.Name)
		})
		result = append(result, kept...)
	}
	return result
}

func baseName(directory string) string {
	return path.Base(strings.ReplaceAll(directory, "\\", "/"))
}

// maximumNestedProjects bounds auto-discovery so a repository of many small configs keeps a bounded scan.
const maximumNestedProjects = 32

// nonProjectFolder names folders holding tests, samples, docs or third-party code.
var nonProjectFolder = regexp.MustCompile(`(?i)^(?:\..*|node_modules|__tests__|__mocks__|__fixtures__|__testfixtures__|tests?|specs?|e2e|[\w.-]+-(?:tests?|e2e)|fixtures?|examples?|samples?|docs?|documentation|vendors?|third[-_]party)$`)

type nestedProjects struct {
	projects   []Package
	omitted    []string
	standalone []string
	// loose are the sources outside every project and package.
	loose []string
}

func (p *planner) nestedProjects(root string, list inventory, grouped []string) nestedProjects {
	groupedFolders := []string{}
	for _, directory := range grouped {
		groupedFolders = append(groupedFolders, relativePosix(root, directory))
	}
	kinds := map[string]string{}
	// A root manifest already gets its own configlessCoverage pass.
	collectPackages := !p.hasSourceManifest(root)
	folderKind := func(folder string) string {
		if kind, ok := kinds[folder]; ok {
			return kind
		}
		kind := "plain"
		if nonProjectFolder.MatchString(path.Base(folder)) || p.isBuildOutputFolder(root, folder) {
			kind = "ignored"
		} else if p.lstatProjectConfig(joinPath(root, folder)) != "" {
			kind = "project"
		} else if collectPackages && p.fs.lstatIsFile(joinPath(root, folder, "package.json")) {
			kind = "package"
		}
		kinds[folder] = kind
		return kind
	}
	found := map[string]bool{}
	foundOrder := []string{}
	standalone, loose := []string{}, []string{}
	for _, file := range list(root, groupedFolders) {
		if !isCheckedSource(file) {
			continue
		}
		segments := strings.Split(file, "/")
		segments = segments[:len(segments)-1]
		configless, owned := false, !collectPackages
		for depth := 1; depth <= len(segments); depth++ {
			folder := strings.Join(segments[:depth], "/")
			kind := folderKind(folder)
			if kind == "plain" {
				continue
			}
			if kind == "package" {
				configless = true
				continue
			}
			// A nested config or ignored directory takes precedence over its package.
			configless, owned = false, true
			if kind == "project" && !found[folder] {
				found[folder] = true
				foundOrder = append(foundOrder, folder)
			}
			break
		}
		switch {
		case configless:
			standalone = append(standalone, joinPath(root, file))
		case !owned:
			loose = append(loose, file)
		}
	}
	folders := []string{}
	for _, folder := range foundOrder {
		// A folder whose config sits above a grouped app would scan that app twice.
		if !slices.ContainsFunc(groupedFolders, func(grouped string) bool { return strings.HasPrefix(grouped, folder+"/") }) {
			folders = append(folders, folder)
		}
	}
	sortLocale(folders)
	result := nestedProjects{projects: []Package{}, omitted: []string{}, standalone: standalone, loose: loose}
	for index, folder := range folders {
		if index >= maximumNestedProjects {
			result.omitted = append(result.omitted, folder)
			continue
		}
		directory := joinPath(root, folder)
		if config := p.projectConfig(directory, nil); config != "" {
			result.projects = append(result.projects, Package{Directory{folder, directory}, config})
		}
	}
	return result
}

// inferredProjects finds the projects of a folder without workspaces: the apps and services folders, then the
// shallowest other sub-folders with their own config.
func (p *planner) inferredProjects(root string, list inventory) nestedProjects {
	if list == nil {
		list = p.listFiles
	}
	if p.projectConfig(root, nil) != "" || p.projectConfigFile(root) != "" {
		return nestedProjects{projects: []Package{}, omitted: []string{}}
	}
	if p.fs.hasWorkspaceDeclaration(root) || p.coveringConfig(root) != "" {
		return nestedProjects{projects: []Package{}, omitted: []string{}}
	}
	grouped := p.groupedProjects(root, list)
	directories := []string{}
	for _, project := range grouped {
		directories = append(directories, project.Directory.Directory)
	}
	nested := p.nestedProjects(root, list, directories)
	nested.projects = append(grouped, nested.projects...)
	return nested
}

// hasInferredSources is whether a folder without a config has sub-folders the source checkers can read.
func (p *planner) hasInferredSources(root string) bool {
	inferred := p.inferredProjects(root, nil)
	return len(inferred.projects) > 0 || len(inferred.standalone) > 0
}
