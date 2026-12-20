// Port of lib/maintainability/entry-points/runtime-directories.ts.
package maintanalysis

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

var fileReaders = jsre.MustCompile(`\b(?:readFile(?:Sync)?|readdir(?:Sync)?|existsSync|createReadStream|sendFile|static)\b`, "")

// Most files never use a runtime file reader. Avoid converting their entire text to runes.
func hasFileReader(text string) bool {
	for _, name := range [...]string{"readFile", "readdir", "existsSync", "createReadStream", "sendFile", "static"} {
		if strings.Contains(text, name) {
			return fileReaders.Test(text)
		}
	}
	return false
}

// `'./data/static/codefixes/' + key` names a folder whose files are read by a computed name.
var folderPrefix = jsre.MustCompile("['\"`](?:\\.\\/)?((?:[\\w.-]+\\/){2,})['\"`]", "g")

// `express.static('public')` and `static(path.join(import.meta.dirname, '..', 'public'))` serve a whole
// folder; the `..` steps are dropped because folders match by name anywhere in the project.
var staticFolder = jsre.MustCompile(`\bstatic\(\s*(?:path\.(?:join|resolve)\(\s*)?(?:(?:__dirname|import\.meta\.dirname)\s*,\s*|process\.cwd\(\)\s*,\s*)?(?:['"]\.\.?['"]\s*,\s*)*['"]([\w./-]+)['"]`, "g")

var leadingDotSlash = jsre.MustCompile(`^\.\/`, "")
var trailingSlash = jsre.MustCompile(`\/$`, "")
var plainFolder = jsre.MustCompile(`^[\w-][\w./-]*$`, "")

// RuntimeDirectories: folders that a source file reads from or serves at runtime, so their files need no import.
func RuntimeDirectories(text string) *jskit.Set[string] {
	directories := jskit.NewSet[string]()
	if !hasFileReader(text) {
		return directories
	}
	var folders []string
	for _, match := range append(folderPrefix.All(text), staticFolder.All(text)...) {
		folder, _ := match.Group(1)
		folder = leadingDotSlash.Replace(folder, func(*jsre.Match) string { return "" })
		folder = trailingSlash.Replace(folder, func(*jsre.Match) string { return "" })
		folders = append(folders, folder)
	}
	// A bare `.` or `..` would claim every file in the project.
	for _, folder := range folders {
		if plainFolder.Test(folder) {
			directories.Add(folder)
		}
	}
	return directories
}

func IsInside(file string, directory string) bool {
	return strings.HasPrefix(file, directory+"/") || strings.Contains(file, "/"+directory+"/")
}
