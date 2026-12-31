package analysismodule

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
)

// packageReach says which packages the code of one package can load: itself and those it depends on. The
// manifests are read when it is first asked.
func packageReach(project scannedProject, inventory []string) func() rootunused.PackageReach {
	return func() rootunused.PackageReach {
		dependencies := map[string]packageDependencies{}
		folderOf := map[string]string{}
		declared, local := map[string]bool{}, map[string]bool{}
		for _, file := range inventory {
			if nodepath.Posix.Basename(file) != "package.json" {
				continue
			}
			folder := nodepath.Posix.Dirname(file)
			manifest := project.readConfig(file)
			depends := packageDependencies{
				runtime: dependencyNames(manifest, "dependencies", "peerDependencies", "optionalDependencies"),
				tools:   dependencyNames(manifest, "devDependencies"),
			}
			name, named := valueOf(manifest, "name").(string)
			// A manifest that only sets a field such as `type` marks a folder of the package around it.
			if !named && len(depends.runtime)+len(depends.tools) == 0 {
				continue
			}
			dependencies[folder] = depends
			for _, dependency := range slices.Concat(depends.runtime, depends.tools) {
				declared[dependency] = true
			}
			for _, dependency := range localDependencies(manifest) {
				local[dependency] = true
			}
			if named {
				folderOf[name] = folder
			}
		}
		packageOf := func(file string) string {
			for folder := nodepath.Posix.Dirname(file); ; folder = nodepath.Posix.Dirname(folder) {
				if _, isPackage := dependencies[folder]; isPackage || folder == "." {
					return folder
				}
			}
		}
		loads := func(importer, target string) bool {
			if importer == target {
				return true
			}
			isIn := func(folder string) func(string) bool {
				return func(name string) bool {
					location, local := folderOf[name]
					return local && location == folder
				}
			}
			return slices.ContainsFunc(dependencies[importer].runtime, isIn(target)) ||
				slices.ContainsFunc(dependencies[importer].tools, isIn(target))
		}
		uses := transitiveUses(dependencies, folderOf)
		// A package can use what another one installs, so a name that any of them declares is a dependency.
		declares := func(specifier string) bool {
			name, _ := packageAndPath(specifier)
			return declared[name] || declared["@types/"+name]
		}
		ofLocalPackage := func(specifier string) (string, bool) {
			name, below := packageAndPath(specifier)
			return below, local[name] && below != ""
		}
		return rootunused.PackageReach{PackageOf: packageOf, Loads: loads, Declares: declares, Uses: uses, OfLocalPackage: ofLocalPackage}
	}
}

// packageAndPath splits `@shop/common/lib/total` into the name of the package and the path in it.
func packageAndPath(specifier string) (name string, below string) {
	name, below, _ = strings.Cut(specifier, "/")
	if strings.HasPrefix(name, "@") {
		var inScope string
		inScope, below, _ = strings.Cut(below, "/")
		name += "/" + inScope
	}
	return name, below
}

// localDependencies are the packages that a manifest takes from a folder. That can be the output of a build, which is
// not in the project.
func localDependencies(manifest jsonObject) []string {
	var names []string
	for _, section := range []string{"dependencies", "devDependencies", "optionalDependencies"} {
		entries, isObject := asJSONObject(valueOf(manifest, section))
		if !isObject {
			continue
		}
		for _, name := range objectKeys(entries) {
			if version, isText := valueOf(entries, name).(string); isText && localVersion.MatchString(version) {
				names = append(names, name)
			}
		}
	}
	return names
}

var localVersion = regexp.MustCompile(`^(?:(?:file|link|portal):)?\.{1,2}/`)

// transitiveUses follows the runtime dependencies of what a package depends on itself. A loader gets its paths from
// them all: a command reads the name of a plugin, and the library below it loads the plugin.
func transitiveUses(dependencies map[string]packageDependencies, folderOf map[string]string) func(string, string) bool {
	reached := map[string]map[string]bool{}
	return func(folder string, used string) bool {
		known, asked := reached[folder]
		if !asked {
			known = map[string]bool{}
			reached[folder] = known
			open := slices.Concat(dependencies[folder].runtime, dependencies[folder].tools)
			for len(open) > 0 {
				next, isLocal := folderOf[open[0]]
				open = open[1:]
				if isLocal && !known[next] {
					known[next] = true
					open = append(open, dependencies[next].runtime...)
				}
			}
		}
		return known[used]
	}
}

type packageDependencies struct{ runtime, tools []string }

func dependencyNames(manifest jsonObject, sections ...string) []string {
	var names []string
	for _, section := range sections {
		if entries, isObject := asJSONObject(valueOf(manifest, section)); isObject {
			names = append(names, objectKeys(entries)...)
		}
	}
	return names
}
