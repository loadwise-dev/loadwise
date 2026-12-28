package quality

import (
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

var (
	testHarnessName   = jsre.MustCompile(`^test[-_.]|[-_.]tests?\.[cm]?[jt]s$`, "")
	commandSeparators = jsre.MustCompile(`&&|\|\||;|\|`, "")
	testScriptRunners = map[string]bool{"node": true, "bun": true, "tsx": true, "ts-node": true}
)

// packageTestScriptContext is the reason for a harness such as `tools/test-sync.mjs` that the package's own test
// script runs: it is test code although no test folder or suffix says so. Both the name and the script are required,
// because a test script also runs builds and checks.
func packageTestScriptContext(fileSystem vfs.FS, fileName string) string {
	if !testHarnessName.Test(tspath.GetBaseFileName(fileName)) {
		return ""
	}
	for directory := tspath.GetDirectoryPath(fileName); ; directory = tspath.GetDirectoryPath(directory) {
		manifest := tspath.CombinePaths(directory, "package.json")
		if fileSystem.FileExists(manifest) {
			relative := system.NormalizeSlashes(system.RelativePosix(directory, fileName))
			if script := testScriptRunning(fileSystem, manifest, relative); script != "" {
				return "The package's `" + script + "` script runs this file as a test, so it is test code, which this rule leaves out."
			}
			return ""
		}
		if tspath.GetDirectoryPath(directory) == directory {
			return ""
		}
	}
}

// testScriptRunning is the first test script, by name, with a command that runs the file, or "".
func testScriptRunning(fileSystem vfs.FS, manifest string, relative string) string {
	parsed, err := system.ParseJsonFile(fileSystem, manifest)
	if err != nil {
		return ""
	}
	fields, _ := parsed.(map[string]any)
	scripts, _ := fields["scripts"].(map[string]any)
	names := []string{}
	for name, value := range scripts {
		command, ok := value.(string)
		if ok && (name == "test" || strings.HasPrefix(name, "test:")) && commandRuns(command, relative) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return slices.Min(names)
}

func commandRuns(command string, relative string) bool {
	for _, segment := range commandSeparators.Split(command) {
		words := strings.Fields(segment)
		if len(words) == 0 || !testScriptRunners[words[0]] {
			continue
		}
		if slices.ContainsFunc(words[1:], func(word string) bool { return path.Clean(strings.Trim(word, `"'`)) == relative }) {
			return true
		}
	}
	return false
}
