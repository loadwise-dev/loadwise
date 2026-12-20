// Port of lib/security/exposure/package-manifest.ts.
// The nearest package.json that answers a question about a file's project, read fresh on every
// call. Callers ask only after a candidate finding, so the walk is rare, and nothing goes stale
// when the editor's long-lived process sees a manifest change.
package secexposure

import (
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// Manifest is a parsed package.json: Record<string, unknown>.
type Manifest map[string]any

var dependencyFields = []string{"dependencies", "devDependencies", "peerDependencies", "optionalDependencies"}

// directoryOfFile is `path.dirname(path.resolve(fileName))` for the absolute, forward-slash file names the engine
// uses.
func directoryOfFile(fileName string) string {
	return tspath.GetDirectoryPath(tspath.NormalizePath(fileName))
}

func readManifest(fileSystem vfs.FS, file string) (Manifest, bool) {
	parsed, err := system.ParseJsonFile(fileSystem, file)
	if err != nil {
		// A missing or malformed manifest answers nothing; the search continues upward.
		return nil, false
	}
	switch value := parsed.(type) {
	case map[string]any:
		return Manifest(value), true
	case []any:
		// `{ ...array }` has only index keys, which no manifest field matches.
		return Manifest{}, true
	}
	return nil, false
}

// dependencyEntry is `Object.entries(dependencies).find(([name]) => name === packageName)?.[1]` for a JSON object or
// array; ok is false when dependencies is not an object.
func dependencyEntry(dependencies any, packageName string) (value any, found bool, isObject bool) {
	switch container := dependencies.(type) {
	case map[string]any:
		value, found = container[packageName]
		return value, found, true
	case []any:
		index, err := strconv.Atoi(packageName)
		if err != nil || strconv.Itoa(index) != packageName || index < 0 || index >= len(container) {
			return nil, false, true
		}
		return container[index], true, true
	}
	return nil, false, false
}

// DeclaredRange is declaredRange; ok is false when the TS returns undefined.
func DeclaredRange(manifest Manifest, packageName string) (declaredRange string, ok bool) {
	for _, field := range dependencyFields {
		value, found, isObject := dependencyEntry(manifest[field], packageName)
		if !isObject || !found {
			continue
		}
		if rangeText, isString := value.(string); isString {
			return rangeText, true
		}
	}
	return "", false
}

// NearestManifestAnswer is nearestManifestAnswer: the first manifest, from the file's directory upward, whose answerOf
// is defined (second result true); false when none. answerOf returns (answer, defined).
func NearestManifestAnswer(fileSystem vfs.FS, fileName string, answerOf func(manifest Manifest, directory string) (answer bool, defined bool)) bool {
	directory := directoryOfFile(fileName)
	for {
		if manifest, ok := readManifest(fileSystem, tspath.CombinePaths(directory, "package.json")); ok {
			if answer, defined := answerOf(manifest, directory); defined {
				return answer
			}
		}
		parent := tspath.GetDirectoryPath(directory)
		if parent == directory {
			return false
		}
		directory = parent
	}
}

// ProjectDeclares is projectDeclares: only the file's own project counts: a nested Vite app under an Astro workspace
// root is not Astro.
func ProjectDeclares(fileSystem vfs.FS, fileName string, packageName string) bool {
	return NearestManifestAnswer(fileSystem, fileName, func(manifest Manifest, _ string) (bool, bool) {
		_, declared := DeclaredRange(manifest, packageName)
		return declared, true
	})
}

func hasDeclaredDependency(manifest Manifest, matches func(name string) bool) bool {
	for _, field := range dependencyFields {
		switch dependencies := manifest[field].(type) {
		case map[string]any:
			for name, rangeText := range dependencies {
				if _, isString := rangeText.(string); isString && matches(name) {
					return true
				}
			}
		case []any:
			for index, rangeText := range dependencies {
				if _, isString := rangeText.(string); isString && matches(strconv.Itoa(index)) {
					return true
				}
			}
		}
	}
	return false
}

// ProjectOrWorkspaceDeclares is projectOrWorkspaceDeclares.
func ProjectOrWorkspaceDeclares(fileSystem vfs.FS, fileName string, matches func(name string) bool) bool {
	projectRoot := ""
	hasProjectRoot := false
	return NearestManifestAnswer(fileSystem, fileName, func(manifest Manifest, directory string) (bool, bool) {
		if !hasProjectRoot {
			projectRoot, hasProjectRoot = directory, true
		}
		if !hasDeclaredDependency(manifest, matches) {
			return false, false
		}
		// Hoisted dependencies count only for members. An unrelated ancestor package proves nothing.
		if directory == projectRoot {
			return true, true
		}
		if isWorkspaceMemberOrUnreadable(fileSystem, directory, projectRoot) {
			return true, true
		}
		return false, false
	})
}

// isWorkspaceMemberOrUnreadable is `try { return isWorkspaceMember(directory, projectRoot) || undefined } catch {
// return undefined }`: the TS throws for an unreadable workspace, which Go raises as a panic. An unreadable workspace
// gives the rule no evidence about its members.
func isWorkspaceMemberOrUnreadable(fileSystem vfs.FS, directory string, projectRoot string) (member bool) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			return
		}
		// A function that is not ported yet is no throw of the TypeScript: its panic goes on to the engine.
		if notPorted, isNotPorted := recovered.(rule.NotPortedError); isNotPorted {
			panic(notPorted)
		}
		member = false
	}()
	return sharedcore.IsWorkspaceMember(fileSystem, directory, projectRoot)
}
