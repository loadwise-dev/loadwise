package analysismodule

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
)

// packageReach says which packages the code of one package can load: itself and those it depends on. The
// manifests are read when it is first asked.
func packageReach(project scannedProject, inventory []string) func() rootunused.PackageReach {
	return func() rootunused.PackageReach {
		dependencies := map[string]packageDependencies{}
		folderOf := map[string]string{}
		declared := map[string]bool{}
		for _, file := range inventory {
			if nodepath.Posix.Basename(file) != "package.json" {
				continue
			}
			folder := nodepath.Posix.Dirname(file)
			manifest := readConfig(project.fileSystem, project.root, file)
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
		// A package can use what another one installs, so a name that any of them declares is a dependency.
		declares := func(specifier string) bool {
			name, rest, _ := strings.Cut(specifier, "/")
			if strings.HasPrefix(name, "@") {
				inScope, _, _ := strings.Cut(rest, "/")
				name += "/" + inScope
			}
			return declared[name] || declared["@types/"+name]
		}
		return rootunused.PackageReach{PackageOf: packageOf, Loads: loads, Declares: declares}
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
