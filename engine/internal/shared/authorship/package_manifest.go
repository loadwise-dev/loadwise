package authorship

import (
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"
)

// packageManifest is what the manifests of one folder say about the packages around it.
type packageManifest struct {
	// The folder is "." at the root of the project.
	folder, name string
	// Every name that the package can depend on.
	mentions map[string]bool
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
		Dependencies, DevDependencies, PeerDependencies, OptionalDependencies map[string]any
	}
	json.Unmarshal([]byte(copies.text(path.Join(folder, "package.json"))), &listed)
	manifest := &packageManifest{name: listed.Name, mentions: make(map[string]bool)}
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

func isNameCharacter(character rune) bool {
	return strings.ContainsRune("-_/@.", character) ||
		character >= '0' && character <= '9' || character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
}
