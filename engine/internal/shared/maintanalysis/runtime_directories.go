package maintanalysis

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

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
	return runtimeDirectories(text, TextMarksOf(text))
}

// The marks spare converting the text to runes for an expression that cannot match: a folder prefix ends with a slash
// and a quote, and a served folder follows the call of static.
func runtimeDirectories(text string, marks TextMarks) *jskit.Set[string] {
	directories := jskit.NewSet[string]()
	if !marks.Has(MarkFileReader) {
		return directories
	}
	var matches []*jsre.Match
	if marks.Has(MarkQuotedFolder) {
		matches = folderPrefix.All(text)
	}
	if marks.Has(MarkStaticCall) {
		matches = append(matches, staticFolder.All(text)...)
	}
	var folders []string
	for _, match := range matches {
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
