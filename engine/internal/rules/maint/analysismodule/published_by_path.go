package analysismodule

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

const publishedByPathReason = "This published package has no entry, and tsconfig.json maps the paths below its name to this folder, so its users import modules by path. " +
	"Check that this one is not part of its public interface before removing it."

// supersededName is the name of a copy that was put aside, which nobody publishes.
var supersededName = regexp.MustCompile(`(?i)[._-](?:old|bak|backup|orig|copy)\.\w+$`)

// explainPublishedByPath gives context to the unused modules of a library that maps `its-name/*` to its sources and
// declares no entry: paths are the only way to import it, and the imports of its users are not in this project.
func explainPublishedByPath(project scannedProject, inventory []string, unused []*rule.Finding) {
	packages := packageFolders(inventory)
	// Only the packages with an unused module are read.
	publishedFolders := map[string][]string{}
	for _, finding := range unused {
		folder := packageFolderOf(finding.File(), packages)
		published, read := publishedFolders[folder]
		if !read {
			published = foldersPublishedByPath(project, folder)
			publishedFolders[folder] = published
		}
		if insideAny(finding.File(), published) && !supersededName.MatchString(finding.File()) {
			hideUnused(finding, publishedByPathReason)
		}
	}
}

// isLibraryWithoutEntry is whether a manifest is of a published package that `import 'its-name'` finds nothing in. An
// application may lack the private field, but asks nothing of a package that installs it.
func isLibraryWithoutEntry(manifest jsonObject) bool {
	for _, entry := range []string{"exports", "main", "module"} {
		if valueOf(manifest, entry) != nil {
			return false
		}
	}
	return valueOf(manifest, "private") != true && valueOf(manifest, "version") != nil &&
		(len(dependencyNames(manifest, "peerDependencies")) > 0 || valueOf(manifest, "publishConfig") != nil)
}

func foldersPublishedByPath(project scannedProject, folder string) []string {
	manifest := project.readConfig(nodepath.Posix.Join(folder, "package.json"))
	name, _ := valueOf(manifest, "name").(string)
	if name == "" || !isLibraryWithoutEntry(manifest) {
		return nil
	}
	options, _ := asJSONObject(valueOf(project.readConfig(nodepath.Posix.Join(folder, "tsconfig.json")), "compilerOptions"))
	if options == nil {
		return nil
	}
	aliases, isObject := asJSONObject(valueOf(options, "paths"))
	if !isObject {
		return nil
	}
	targets, _ := valueOf(aliases, name+"/*").([]any)
	base, _ := valueOf(options, "baseUrl").(string)
	var folders []string
	for _, target := range targets {
		if path, isPath := target.(string); isPath && strings.HasSuffix(path, "/*") {
			folders = append(folders, nodepath.Posix.Join(folder, base, strings.TrimSuffix(path, "/*")))
		}
	}
	return folders
}

func packageFolderOf(file string, packages map[string]bool) string {
	folder := nodepath.Posix.Dirname(file)
	for folder != "." && folder != "/" && !packages[folder] {
		folder = nodepath.Posix.Dirname(folder)
	}
	return folder
}
