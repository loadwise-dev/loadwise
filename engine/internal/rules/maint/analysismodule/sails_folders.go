package analysismodule

import (
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const (
	sailsReason        = "Sails loads the modules of this folder by their path, so no import is expected."
	sailsServiceReason = "Sails loads this file and offers it by its name, which another file of this package uses, so no import is expected."
)

var (
	sailsFolder = regexp.MustCompile(`^(?:api/(controllers|models|policies|services|helpers|responses|hooks)|config)/`)
	// The hook of Sails that loads each folder. `.sailsrc` can switch it off.
	sailsHooks = map[string]string{"models": "orm", "policies": "policies", "services": "services", "helpers": "helpers", "responses": "responses", "hooks": "userhooks"}
)

// sailsLoads covers what Sails loads at its start. Sails only offers a service or a helper, so one that no other file
// names is unused all the same.
func sailsLoads(here loadingPackage) []configuredLoad {
	if !here.declares("sails") {
		return nil
	}
	hooks, _ := asJSONObject(valueOf(here.project.readConfig(nodepath.Posix.Join(here.directory, ".sailsrc")), "hooks"))
	// Sails 1 has its models from a package of its own.
	hasModels := here.major("sails") == "0" || here.declares("sails-hook-orm")
	loadedFolder := func(relative string) (string, bool) {
		found := sailsFolder.FindStringSubmatch(relative)
		if found == nil || found[1] == "models" && !hasModels {
			return "", false
		}
		hook := sailsHooks[found[1]]
		return found[1], hooks == nil || hook == "" || valueOf(hooks, hook) != false
	}
	words := sync.OnceValue(here.wordsOfScripts)
	return []configuredLoad{
		{reason: sailsReason, holds: func(relative string) bool {
			folder, loaded := loadedFolder(relative)
			return loaded && folder != "services" && folder != "helpers"
		}},
		{reason: sailsServiceReason, holds: func(relative string) bool {
			folder, loaded := loadedFolder(relative)
			return loaded && (folder == "services" || folder == "helpers") && words().usedOutside(relative)
		}},
	}
}

// scriptWords holds the one file that has each word, or the empty text for a word of several files.
type scriptWords map[string]string

var scriptWord = regexp.MustCompile(`\w+`)

// wordsOfScripts reads the scripts of the package once for all its services.
func (here loadingPackage) wordsOfScripts() scriptWords {
	words := scriptWords{}
	for file := range here.inventory {
		relative, inside := strings.CutPrefix(file, here.directory+"/")
		if !inside && here.directory != "." || !sourcePath.Test(file) {
			continue
		}
		for _, word := range scriptWord.FindAllString(readSmallFile(here.project.fileSystem, here.project.root, file), -1) {
			word = strings.ToLower(word)
			if known, seen := words[word]; !seen {
				words[word] = relative
			} else if known != relative {
				words[word] = ""
			}
		}
	}
	return words
}

// usedOutside is whether another file has the name of this one. Sails offers `format-date.js` as formatDate.
func (words scriptWords) usedOutside(relative string) bool {
	name := nodepath.Posix.Basename(relative)
	name = strings.ToLower(strings.ReplaceAll(strings.TrimSuffix(name, nodepath.Posix.Extname(name)), "-", ""))
	file, seen := words[name]
	return seen && file != relative
}
