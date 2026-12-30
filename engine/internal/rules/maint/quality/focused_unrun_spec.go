package quality

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const unrunSpecReason = "The test targets in angular.json list the specs they run, and this file is in none of the lists, so its focus does not narrow a configured run."

// otherRunnerConfigs are files with which another runner can pick up the spec on its own terms.
var otherRunnerConfigs = []string{
	"jest.config.js", "jest.config.ts", "jest.config.mjs", "jest.config.cjs", "jest.config.json",
	"vitest.config.ts", "vitest.config.js", "vitest.config.mts", "vitest.config.mjs", "vitest.workspace.ts",
	"vite.config.ts", "vite.config.js", "vite.config.mts", "vite.config.mjs",
	"playwright.config.ts", "playwright.config.js", "wdio.conf.js", "wdio.conf.ts",
	".mocharc.js", ".mocharc.cjs", ".mocharc.json", ".mocharc.yml", ".mocharc.yaml",
}

var (
	// Component and end-to-end specs (`login.cy.ts`, `app.e2e-spec.ts`) belong to a runner of their own.
	unitSpecName       = jsre.MustCompile(`\.(?:spec|test)\.tsx?$`, "")
	otherRunnerCommand = jsre.MustCompile(`--include\b|\b(?:jest|vitest|mocha|jasmine|web-test-runner|wtr)\b|\bkarma start\b`, "")
)

// unlistedSpecContext is the reason for a spec that the Angular workspace above it leaves out of every test run, or "".
// Anything that could run the file anyway, or a configuration that cannot be read, answers "". file is fileName
// relative to the project, whose top folder can hold the runner of a whole monorepo.
func unlistedSpecContext(fileSystem vfs.FS, fileName, file string) string {
	if !unitSpecName.Test(file) {
		return ""
	}
	top := strings.TrimSuffix(fileName, "/"+system.NormalizeSlashes(file))
	isLeftOut := false
	for directory := tspath.GetDirectoryPath(fileName); ; directory = tspath.GetDirectoryPath(directory) {
		if hasOtherRunner(fileSystem, directory) {
			return ""
		}
		workspace := tspath.CombinePaths(directory, "angular.json")
		if !isLeftOut && fileSystem.FileExists(workspace) {
			relative := system.NormalizeSlashes(system.RelativePosix(directory, fileName))
			if isLeftOut = angularLeavesOut(fileSystem, workspace, relative); !isLeftOut {
				return ""
			}
		}
		if directory == top || tspath.GetDirectoryPath(directory) == directory {
			break
		}
	}
	if isLeftOut {
		return unrunSpecReason
	}
	return ""
}

// hasOtherRunner also answers true for a script that starts another unit test runner, or names specs with `--include`.
func hasOtherRunner(fileSystem vfs.FS, directory string) bool {
	if slices.ContainsFunc(otherRunnerConfigs, func(name string) bool {
		return fileSystem.FileExists(tspath.CombinePaths(directory, name))
	}) {
		return true
	}
	manifest, err := system.ParseJsonFile(fileSystem, tspath.CombinePaths(directory, "package.json"))
	if err != nil {
		return false
	}
	fields, _ := manifest.(map[string]any)
	if fields["jest"] != nil {
		return true
	}
	scripts, _ := fields["scripts"].(map[string]any)
	for _, script := range scripts {
		if command, ok := script.(string); ok && otherRunnerCommand.Test(command) {
			return true
		}
	}
	return false
}

// angularLeavesOut requires a test target for the project whose sources hold the file, an explicit include list on
// every such target, and no list anywhere in the workspace that matches the file. A spec outside the source folder,
// such as `e2e/`, was never this target's to run.
func angularLeavesOut(fileSystem vfs.FS, workspace string, relative string) bool {
	parsed, err := system.ParseJsonFile(fileSystem, workspace)
	if err != nil {
		return false
	}
	config, _ := parsed.(map[string]any)
	projects, _ := config["projects"].(map[string]any)
	ownerTargets := 0
	for _, value := range projects {
		project, _ := value.(map[string]any)
		root := cleanFolder(project["root"])
		sourceRoot := cleanFolder(project["sourceRoot"])
		if sourceRoot == "" {
			sourceRoot = strings.TrimPrefix(root+"/src", "/")
		}
		holdsFile := root == "" || strings.HasPrefix(relative, root+"/")
		for _, target := range testTargets(project) {
			lists, explicit := includeLists(target)
			if holdsFile && !explicit || listsSpec(fileSystem, lists, relative, root, sourceRoot) {
				return false
			}
			if holdsFile && strings.HasPrefix(relative, sourceRoot+"/") {
				ownerTargets++
			}
		}
	}
	return ownerTargets > 0
}

func cleanFolder(value any) string {
	folder, _ := value.(string)
	folder = strings.Trim(strings.TrimPrefix(system.NormalizeSlashes(folder), "./"), "/")
	if folder == "." {
		return ""
	}
	return folder
}

func targetBuilder(target map[string]any) string {
	if executor, ok := target["executor"].(string); ok {
		return executor
	}
	builder, _ := target["builder"].(string)
	return builder
}

// testTargets are the targets that run specs, by their name or their builder.
func testTargets(project map[string]any) []map[string]any {
	targets, _ := project["architect"].(map[string]any)
	if targets == nil {
		targets, _ = project["targets"].(map[string]any)
	}
	found := []map[string]any{}
	for name, value := range targets {
		target, _ := value.(map[string]any)
		builder := targetBuilder(target)
		if name == "test" || strings.Contains(builder, "karma") || strings.Contains(builder, "jest") || strings.HasSuffix(builder, ":unit-test") {
			found = append(found, target)
		}
	}
	return found
}

// includeLists is every include entry of a Karma or unit-test target. explicit is false when the target can run
// specs that no list names: no list, a `main` script that loads specs itself, or a runner config of its own.
func includeLists(target map[string]any) (entries []string, explicit bool) {
	builder := targetBuilder(target)
	known := strings.HasSuffix(builder, ":karma") || strings.HasSuffix(builder, ":unit-test")
	options, _ := target["options"].(map[string]any)
	settings := []map[string]any{options}
	configurations, _ := target["configurations"].(map[string]any)
	for _, value := range configurations {
		configuration, _ := value.(map[string]any)
		settings = append(settings, configuration)
	}
	explicit = known && options["include"] != nil
	for _, setting := range settings {
		if setting["main"] != nil || setting["runnerConfig"] != nil {
			explicit = false
		}
		values, _ := setting["include"].([]any)
		for _, value := range values {
			if entry, ok := value.(string); ok {
				entries = append(entries, entry)
			}
		}
	}
	return entries, explicit && len(entries) > 0
}

var specGlobs = rule.NewKey[*rule.Memo[string, *system.GlobPattern]]("quality.spec-globs")

func specGlob(fileSystem vfs.FS, pattern string) *system.GlobPattern {
	carrier, ok := fileSystem.(interface{ LoadwiseScan() *rule.Scan })
	if !ok || carrier.LoadwiseScan() == nil {
		return system.GlobExpression(pattern)
	}
	globs := specGlobs.InScan(carrier.LoadwiseScan(), func() *rule.Memo[string, *system.GlobPattern] {
		return &rule.Memo[string, *system.GlobPattern]{}
	})
	return globs.Get(pattern, func() *system.GlobPattern { return system.GlobExpression(pattern) })
}

// listsSpec reads an entry as Angular does, from the workspace or from the project's own folders. An entry that names
// a source file stands for the spec beside it. One that climbs out of its folder is not resolved and counts as a match.
func listsSpec(fileSystem vfs.FS, entries []string, relative, root, sourceRoot string) bool {
	candidates := []string{relative}
	for _, folder := range []string{root, sourceRoot} {
		if folder != "" && strings.HasPrefix(relative, folder+"/") {
			candidates = append(candidates, strings.TrimPrefix(relative, folder+"/"))
		}
	}
	return slices.ContainsFunc(entries, func(entry string) bool {
		pattern := strings.Trim(strings.TrimPrefix(system.NormalizeSlashes(entry), "./"), "/")
		if strings.Contains(pattern, "..") {
			return true
		}
		besideSource := strings.TrimSuffix(pattern, ".ts") + ".spec.ts"
		isGlob := strings.ContainsAny(pattern, "*?{[(")
		isFolder := !isGlob && !strings.HasSuffix(pattern, ".ts")
		matches := func(candidate string) bool { return candidate == pattern }
		if isGlob {
			matches = specGlob(fileSystem, pattern).Test
		}
		return slices.ContainsFunc(candidates, func(candidate string) bool {
			return matches(candidate) || candidate == besideSource || isFolder && strings.HasPrefix(candidate, pattern+"/")
		})
	})
}
