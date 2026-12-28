package rootunused

import (
	"path"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// loadPlaces finds what the paths of dynamic loads stand for in the project.
type loadPlaces struct {
	files      []string
	workspaces *jskit.Map[string, string]
	packages   func() PackageReach
	// folders are those with a file at any depth, collected when the first path asks.
	folders map[string]bool
}

// projectPath is a path of architecture.LoadedPaths as matchesPath takes it, or empty for one of an installed package.
func (places *loadPlaces) projectPath(loaded string) string {
	if strings.HasPrefix(loaded, "*") {
		return loaded
	}
	if strings.HasPrefix(loaded, "./") {
		return places.whereSourcesAre(loaded)
	}
	if places.workspaces != nil {
		name, _, _ := strings.Cut(loaded, "/")
		if strings.HasPrefix(name, "@") {
			_, rest, _ := strings.Cut(loaded, "/")
			unscoped, _, _ := strings.Cut(rest, "/")
			name += "/" + unscoped
		}
		if folder, isLocal := places.workspaces.Get(name); isLocal && len(loaded) > len(name) {
			return places.whereSourcesAre("./" + path.Join(folder, loaded[len(name):]))
		}
	}
	if places.packages != nil && places.packages().Declares(loaded) {
		return ""
	}
	return "*/" + loaded
}

// whereSourcesAre widens a path in a folder without scripts to every folder of that name. The code of a bundle or of a
// build runs from another folder than its source, and its paths start there.
func (places *loadPlaces) whereSourcesAre(loaded string) string {
	literal, _, _ := strings.Cut(loaded, "*")
	folder := path.Clean(literal[:strings.LastIndexByte(literal, '/')])
	if folder == "." || places.holdFiles(folder) {
		return loaded
	}
	return "*/" + path.Base(folder) + "/" + loaded[strings.LastIndexByte(literal, '/')+1:]
}

func (places *loadPlaces) holdFiles(folder string) bool {
	if places.folders == nil {
		places.folders = map[string]bool{}
		for _, file := range places.files {
			for above := path.Dir(file); above != "." && !places.folders[above]; above = path.Dir(above) {
				places.folders[above] = true
			}
		}
	}
	return places.folders[folder]
}
