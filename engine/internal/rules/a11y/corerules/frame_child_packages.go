// Port of lib/accessibility/frame-child-packages.ts.
package corerules

import (
	"encoding/json"
	"iter"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const (
	documentedKbarVersion = "0.1.0-beta.36"
	manifestBytes         = 512 * 1024
	lockfileBytes         = 2 * 1024 * 1024
)

var kbarOwnerManifest = jsre.MustCompile(`[/\\]node_modules[/\\]kbar[/\\]package\.json$`, "i")
var nextAppPage = jsre.MustCompile(`^(?:src\/)?app\/(?:.*\/)?page\.[jt]sx$`, "i")

// nodeDirname is path.dirname for the forward-slash names the compiler uses; a root is its own parent.
func nodeDirname(file string) string {
	trimmed := strings.TrimRight(file, "/")
	if trimmed == "" {
		if file == "" {
			return "."
		}
		return "/"
	}
	if isDriveLetter(trimmed) {
		return trimmed + "/"
	}
	cut := strings.LastIndex(trimmed, "/")
	if cut < 0 {
		return "."
	}
	if cut == 0 {
		return "/"
	}
	directory := strings.TrimRight(trimmed[:cut], "/")
	if directory == "" {
		return "/"
	}
	if isDriveLetter(directory) {
		return directory + "/"
	}
	return directory
}

// isDriveLetter is a bare Windows drive such as `C:`, whose root `C:/` is its own parent.
func isDriveLetter(text string) bool {
	return len(text) == 2 && text[1] == ':' && ((text[0] >= 'a' && text[0] <= 'z') || (text[0] >= 'A' && text[0] <= 'Z'))
}

// nodeBasename is path.posix.basename(file).
func nodeBasename(file string) string {
	trimmed := strings.TrimRight(file, "/")
	return trimmed[strings.LastIndex(trimmed, "/")+1:]
}

// joinPath is path.join(directory, name) for a plain name.
func joinPath(directory string, name string) string {
	if strings.HasSuffix(directory, "/") {
		return directory + name
	}
	return directory + "/" + name
}

// samePath compares two real paths the way the file system does.
func samePath(fileSystem vfs.FS, left string, right string) bool {
	if fileSystem.UseCaseSensitiveFileNames() {
		return left == right
	}
	return strings.EqualFold(left, right)
}

// readPackageText: ok is false where the TypeScript returns undefined. The lstat, open and fstat checks on the entry
// become FileExists (which follows a link, so the entry is not checked for being one) and the comparison of the
// real path of the file with that of its directory, which still rejects a link at the file itself. The bytes are
// read as they are on disk, so a byte order mark stays in the text as Buffer.toString('utf8') keeps it.
func readPackageText(fileSystem vfs.FS, file string, byteLimit int) (text string, ok bool) {
	if !fileSystem.FileExists(file) {
		return "", false
	}
	// A checkout can be reached through a junction. Keep rejecting links at the manifest or lockfile itself.
	expected := joinPath(fileSystem.Realpath(nodeDirname(file)), nodeBasename(file))
	if !samePath(fileSystem, expected, fileSystem.Realpath(file)) {
		return "", false
	}
	content, read := rule.ReadFileBytes(fileSystem, file)
	if !read || len(content) > byteLimit || !utf8.Valid(content) {
		return "", false
	}
	return string(content), true
}

func repositoryBoundary(fileSystem vfs.FS, directory string) bool {
	gitEntry := joinPath(directory, ".git")
	return directory == nodeDirname(directory) || entryExists(fileSystem, gitEntry)
}

// entryExists is a truthy `fs.lstatSync(entry, { throwIfNoEntry: false })`: a file or a directory.
func entryExists(fileSystem vfs.FS, entry string) bool {
	return fileSystem.FileExists(entry) || fileSystem.DirectoryExists(entry)
}

// readManifest returns nil where the TypeScript returns undefined; a text that does not parse throws there, and every
// caller turns the throw into the same false, so it is nil here too.
func readManifest(fileSystem vfs.FS, file string) map[string]any {
	text, ok := readPackageText(fileSystem, file, manifestBytes)
	if !ok || text == "" {
		return nil
	}
	var manifest any
	if json.Unmarshal([]byte(text), &manifest) != nil {
		return nil
	}
	record, isRecord := manifest.(map[string]any)
	if !isRecord {
		return nil
	}
	return record
}

// nearestManifest: ok is false where the TypeScript returns undefined.
func nearestManifest(fileSystem vfs.FS, file string) (manifest string, ok bool) {
	for directory := nodeDirname(file); ; directory = nodeDirname(directory) {
		manifestPath := joinPath(directory, "package.json")
		if entryExists(fileSystem, manifestPath) {
			return manifestPath, true
		}
		if repositoryBoundary(fileSystem, directory) {
			return "", false
		}
	}
}

// recordAt is `isRecord(value[key])` as a map.
func recordAt(record map[string]any, key string) (map[string]any, bool) {
	nested, isRecord := record[key].(map[string]any)
	return nested, isRecord
}

func hasUnpatchedPin(fileSystem vfs.FS, manifestPath string) bool {
	manifest := readManifest(fileSystem, manifestPath)
	dependencies, hasDependencies := recordAt(manifest, "dependencies")
	if !hasDependencies || dependencies["kbar"] != documentedKbarVersion {
		return false
	}
	for directory := nodeDirname(manifestPath); ; directory = nodeDirname(directory) {
		lockfile := joinPath(directory, "yarn.lock")
		if entryExists(fileSystem, lockfile) {
			root := readManifest(fileSystem, joinPath(directory, "package.json"))
			if root == nil {
				return false
			}
			if resolutions, hasResolutions := recordAt(root, "resolutions"); hasResolutions {
				for resolution := range resolutions {
					if strings.Contains(resolution, "kbar") {
						return false
					}
				}
			}
			lock, read := readPackageText(fileSystem, lockfile, lockfileBytes)
			if !read || lock == "" {
				return false
			}
			locator := "kbar@npm:" + documentedKbarVersion
			lines := splitLines(lock)
			start := indexOfLine(lines, "\""+locator+"\":")
			version := "  version: " + documentedKbarVersion
			return start >= 0 &&
				!strings.Contains(lock, "kbar@patch:") &&
				!strings.Contains(lock, "patch:kbar") &&
				start+2 < len(lines) &&
				lines[start+1] == version &&
				lines[start+2] == "  resolution: \""+locator+"\""
		}
		if repositoryBoundary(fileSystem, directory) {
			return false
		}
	}
}

// splitLines is lock.split(/\r?\n/).
func splitLines(text string) []string {
	lines := strings.Split(text, "\n")
	for index := 0; index < len(lines)-1; index++ {
		lines[index] = strings.TrimSuffix(lines[index], "\r")
	}
	return lines
}

// indexOfLine is lines.indexOf(line).
func indexOfLine(lines []string, line string) int {
	for index, candidate := range lines {
		if candidate == line {
			return index
		}
	}
	return -1
}

func hasPinnedProviderOwner(fileSystem vfs.FS, declarationFile string) bool {
	owner, found := nearestManifest(fileSystem, fileSystem.Realpath(declarationFile))
	if !found || !kbarOwnerManifest.Test(owner) {
		return false
	}
	installed := readManifest(fileSystem, owner)
	return installed != nil && installed["name"] == "kbar" && installed["version"] == documentedKbarVersion
}

func isNextAppRoute(fileSystem vfs.FS, file string) bool {
	owner, found := nearestManifest(fileSystem, file)
	if !found {
		return false
	}
	base := nodeDirname(owner)
	prefix := base
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	// A file outside the manifest's directory gives a `../` path, which the pattern below rejects.
	if len(file) < len(prefix) || !samePath(fileSystem, file[:len(prefix)], prefix) {
		return false
	}
	relative := strings.ReplaceAll(file[len(prefix):], "\\", "/")
	if !nextAppPage.Test(relative) {
		return false
	}
	manifest := readManifest(fileSystem, owner)
	dependencies, hasDependencies := recordAt(manifest, "dependencies")
	if !hasDependencies {
		return false
	}
	_, isString := dependencies["next"].(string)
	return isString
}

// pathsMatchModule is `Object.keys(program.getCompilerOptions().paths ?? {}).some(...)` for one module name: a
// `paths` key either names it or is a wildcard pattern it fits.
func pathsMatchModule(patterns iter.Seq[string], moduleName string) bool {
	for pattern := range patterns {
		if pattern == moduleName {
			return true
		}
		split := strings.Index(pattern, "*")
		if split >= 0 && strings.HasPrefix(moduleName, pattern[:split]) && strings.HasSuffix(moduleName, pattern[split+1:]) {
			return true
		}
	}
	return false
}

func knownProvider(state *frameSpreadState) providerContract {
	return func(tag *ast.Node, typeChecker *checker.Checker) bool {
		binding := securitybindings.ImportedFrom(tag, typeChecker)
		if binding == nil || binding.Module != "kbar" || !exportedIs(binding.Exported, "KBarProvider") {
			return false
		}
		if pathsMatchModule(state.compilerPaths(), "kbar") {
			return false
		}
		tagSymbol := typeChecker.GetSymbolAtLocation(tag)
		if tagSymbol == nil || !coresyntaxast.HasBitFlag(tagSymbol.Flags, ast.SymbolFlagsAlias) {
			return false
		}
		resolved := typeChecker.GetAliasedSymbol(tagSymbol)
		declaration := valueOrFirstDeclaration(resolved)
		if declaration != nil && !hasPinnedProviderOwner(state.fileSystem, ast.GetSourceFileOfNode(declaration).FileName()) {
			return false
		}
		owner, found := nearestManifest(state.fileSystem, ast.GetSourceFileOfNode(tag).FileName())
		if !found {
			return false
		}
		if _, known := state.projectPackages[owner]; !known {
			state.projectPackages[owner] = hasUnpatchedPin(state.fileSystem, owner)
		}
		return state.projectPackages[owner]
	}
}
