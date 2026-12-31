package authorship

import (
	"encoding/json"
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// packageManifest is what the manifests of one folder say about the packages around it.
type packageManifest struct {
	// The folder is "." at the root of the project.
	folder, name string
	// Every name that the package can depend on.
	mentions map[string]bool
	// The Node packages that its own code runs with, without the tools it is built with.
	runtime map[string]any
	// npm refuses to publish a private package.
	private bool
	// The packages of this project that it installs: a folder, or a name in its workspace.
	local []string
}

type packageKey struct {
	project *ecosystem
	folder  string
}

func (copies *Judge) manifestOf(folder string, project *ecosystem) *packageManifest {
	key := packageKey{project, folder}
	known := copies.manifests[key]
	if known == nil {
		known = copies.readManifest(folder, project)
		known.folder = path.Clean(folder)
		copies.manifests[key] = known
	}
	return known
}

func (copies *Judge) readManifest(folder string, project *ecosystem) *packageManifest {
	if project == nodeProject {
		return copies.readNodeManifest(folder)
	}
	manifest := &packageManifest{mentions: make(map[string]bool)}
	for _, file := range project.manifests {
		text := copies.text(path.Join(folder, file))
		// A whole name counts: cart is not a mention of cart-ui.
		for _, name := range strings.FieldsFunc(text, func(character rune) bool { return !isNameCharacter(character) }) {
			manifest.mentions[name] = true
		}
		if found := namePattern(file).FindStringSubmatch(text); found != nil && manifest.name == "" {
			manifest.name = found[1]
		}
		if project == goProject {
			for _, replacement := range goLocalReplace.FindAllStringSubmatch(text, -1) {
				copies.addLocalFolder(manifest, path.Join(folder, replacement[1]), project)
			}
		}
	}
	return manifest
}

// readNodeManifest reads the dependency lists only: a script or a keyword can share the name of a neighbour called web
// or server.
func (copies *Judge) readNodeManifest(folder string) *packageManifest {
	var listed struct {
		Name                                                                  string
		Private                                                               bool
		Dependencies, DevDependencies, PeerDependencies, OptionalDependencies map[string]any
	}
	json.Unmarshal([]byte(copies.text(path.Join(folder, "package.json"))), &listed)
	manifest := &packageManifest{name: listed.Name, mentions: make(map[string]bool), runtime: listed.Dependencies, private: listed.Private}
	for _, installed := range []map[string]any{listed.Dependencies, listed.DevDependencies, listed.PeerDependencies, listed.OptionalDependencies} {
		for name, version := range installed {
			manifest.mentions[name] = true
			source, _ := version.(string)
			if strings.HasPrefix(source, "workspace:") {
				manifest.local = append(manifest.local, name)
			} else if location := nodeLocalFolder.FindStringSubmatch(source); location != nil {
				copies.addLocalFolder(manifest, path.Join(folder, location[1]), nodeProject)
			}
		}
	}
	return manifest
}

// addLocalFolder leaves out archives and folders outside the project: no shared function can go there.
func (copies *Judge) addLocalFolder(manifest *packageManifest, folder string, project *ecosystem) {
	if folder != ".." && !strings.HasPrefix(folder, "../") && copies.holdsOne(folder, project.manifests) {
		manifest.local = append(manifest.local, folder)
	}
}

var (
	tomlName        = regexp.MustCompile(`(?m)^name\s*=\s*["']([^"'\n]+)["']`)
	setupName       = regexp.MustCompile(`\bname\s*=\s*["']([^"'\n]+)["']`)
	goLocalReplace  = regexp.MustCompile(`(?m)^\s*[^\s/].*=>\s*"?(\.\.?(?:/[^\s"]*)?)`)
	nodeLocalFolder = regexp.MustCompile(`^(?:file|link|portal):(.+)$`)
)

func namePattern(manifest string) *regexp.Regexp {
	switch manifest {
	case "go.mod":
		return goModule
	case "setup.py":
		return setupName
	}
	return tomlName
}

// areConnected tells whether one of the packages depends on another one, or two of them on the same local package.
func areConnected(packages []*packageManifest) bool {
	users := make(map[string]*packageManifest)
	for _, user := range packages {
		for _, local := range user.local {
			if other := users[local]; other != nil && other != user {
				return true
			}
			users[local] = user
		}
		for _, other := range packages {
			// An application that began as a copy of the other can still carry its name.
			if other.name != "" && other.name != user.name && user.mentions[other.name] || slices.Contains(user.local, other.folder) {
				return true
			}
		}
	}
	return false
}

// A package in such a folder shows others how to begin and leaves the project as a copy, whatever it installs. Unlike
// scaffoldFolder this accepts the word as a part of the name, as in shop-template or examples-v2.
var copiedOutFolder = regexp.MustCompile(`(?i)(?:^|[/_.-])(?:templates?|starters?|boilerplates?|scaffolds?|examples?|samples?|demos?)[/_.-]`)

// standsAlone is true for the folder of a library copy, a starter, an example or a test fixture.
func standsAlone(folder string) bool {
	folder += "/"
	return vendorPath.MatchString(folder) || copiedOutFolder.MatchString(folder) || testTooling.MatchString(folder)
}

// useProjectPackage tells whether two of the packages run with one that this project publishes. A shared function can
// be published with it.
func (copies *Judge) useProjectPackage(packages []*packageManifest) bool {
	used := make(map[string]bool)
	for _, user := range packages {
		if standsAlone(user.folder) {
			continue
		}
		for name := range user.runtime {
			if used[name] && copies.publishedPackages()[name] {
				return true
			}
			used[name] = true
		}
	}
	return false
}

// publishedPackages are the names of the Node packages that this project can publish. A private application can carry
// the name of the library it is built on, and a name that two folders carry does not say which one is installed.
func (copies *Judge) publishedPackages() map[string]bool {
	if copies.published != nil {
		return copies.published
	}
	copies.published = make(map[string]bool)
	for folder := range copies.identity().manifests {
		if standsAlone(folder) {
			continue
		}
		manifest := copies.manifestOf(folder, nodeProject)
		_, carried := copies.published[manifest.name]
		copies.published[manifest.name] = !carried && !manifest.private
	}
	return copies.published
}

func isNameCharacter(character rune) bool {
	return strings.ContainsRune("-_/@.", character) ||
		character >= '0' && character <= '9' || character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
}
