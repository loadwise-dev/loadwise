package reportcontext

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// A folder of this name is read by tools, never served.
var testDataDirectory = regexp.MustCompile(`(?i)(?:^|/)testdata/`)
var testingDirectory = regexp.MustCompile(`(?i)(?:^|/)testing/`)
var testSuiteFolders = []string{"tests", "test", "__tests__", "specs", "integration", "e2e", "fixtures"}
var specimenPage = regexp.MustCompile(`(?i)(?:^|/)((?:style-?guide|kitchen-?sink)[\w-]*)\.html?$`)

// MarkupSpecimenReason says why a page exists to feed tests or to show markup, or "". scoped is the file below its
// project, so folders above the project do not count. Test directories the shared test path kinds already name are
// left to them.
func MarkupSpecimenReason(fileSystem vfs.FS, file string, scoped string) string {
	file, scoped = normalizeSlashes(file), normalizeSlashes(scoped)
	if testDataDirectory.MatchString(scoped) || fileSystem != nil && inTestingTree(fileSystem, file, scoped) {
		return "This page is test input, not a page people open; its markup may be wrong on purpose."
	}
	if fileSystem != nil && routedStyleGuide(fileSystem, file) {
		return "This style guide page only shows markup samples; it collects nothing from the people who use the product."
	}
	return ""
}

// inTestingTree: "testing" alone can be a documentation topic, so the folder must also hold a test suite.
func inTestingTree(fileSystem vfs.FS, file string, scoped string) bool {
	found := testingDirectory.FindStringIndex(scoped)
	if found == nil || !strings.HasSuffix(file, scoped) {
		return false
	}
	directory := file[:len(file)-len(scoped)+found[1]-1]
	return slices.ContainsFunc(fileSystem.GetAccessibleEntries(directory).Directories, func(name string) bool {
		return slices.Contains(testSuiteFolders, strings.ToLower(name))
	})
}

// routedStyleGuide: the script beside a style guide template registers a route of that name.
func routedStyleGuide(fileSystem vfs.FS, file string) bool {
	found := specimenPage.FindStringSubmatch(file)
	if found == nil {
		return false
	}
	route := regexp.MustCompile(`['"\x60]/?` + regexp.QuoteMeta(found[1]) + `['"\x60]`)
	stem := strings.TrimSuffix(file, tspath.GetAnyExtensionFromPath(file, nil, false))
	return slices.ContainsFunc([]string{".js", ".ts"}, func(extension string) bool {
		script, ok := fileSystem.ReadFile(stem + extension)
		return ok && route.MatchString(script)
	})
}
