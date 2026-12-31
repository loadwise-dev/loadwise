package lwconfig

// What a watching process remembers of a config: the files it loads beside itself, and the loaded chain it hands each
// refresh.

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// ConfigDependencies loads the config as LoadConfig does and lists the other files that loading names: the extends
// chain and the rule packs. The list is complete up to the first broken file, so its repair is noticed.
func ConfigDependencies(directory string, explicit *string, cwd string, getenv func(string) string) ([]string, *Loaded, error) {
	loaded, err := LoadConfig(directory, explicit, cwd, getenv)
	filename := ""
	switch {
	case explicit == nil:
		filename = ProjectConfigFile(directory)
	case jsTrim(*explicit) != "":
		filename = resolvePath(cwd, *explicit)
	}
	var attempted []string
	seen := map[string]bool{}
	for filename != "" && !seen[filename] && len(seen) <= maxInheritanceFiles {
		seen[filename] = true
		contents, readErr := readConfigFile(filename)
		if readErr != nil {
			break
		}
		parsed, parseErr := parseConfigSource(filename, contents)
		if parseErr != nil {
			break
		}
		for _, requested := range parsed.packPaths {
			candidate := resolvePath(parsed.directory, requested)
			if packedFilename.MatchString(requested) && system.IsPathInside(parsed.directory, candidate) {
				attempted = append(attempted, candidate)
			}
		}
		filename = parsed.parentPath
		if filename != "" {
			attempted = append(attempted, filename)
		}
	}
	return attempted, loaded, err
}

// Previous is the loaded chain in the form SettingsFromPrevious reads.
func (loaded *Loaded) Previous() (*PreviousConfig, error) {
	if loaded == nil {
		return nil, nil
	}
	config, err := json.Marshal(loaded.Config)
	if err != nil {
		return nil, err
	}
	parent, err := loaded.Parent.Previous()
	if err != nil {
		return nil, err
	}
	return &PreviousConfig{Filename: loaded.Filename, Directory: loaded.Directory, Config: config, Parent: parent,
		DeclarativeRules: loaded.DeclarativeRules}, nil
}
