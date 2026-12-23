// A tsconfig without `allowJs` leaves the project's JavaScript out of its program, while the maintainability check
// still reads it. A config the scan found itself has those files checked in a program of their own, so a missing
// `allowJs` never hides code from the performance and security checks; a config named on the command line is scanned
// exactly, and a note names what it leaves out.
package perfanalysis

import (
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// LeftOutScope is a folder scanned with configs that have `allowJs` off, and whether the JavaScript they leave out is
// checked.
type LeftOutScope struct {
	Configs       []string
	ChecksLeftOut bool
}

// UnscannedJavaScriptResult is the `{ files, note }` object unscannedJavaScript returns.
type UnscannedJavaScriptResult struct {
	Files []string
	// Note prints the notes once the files are checked.
	Note func()
}

// listFiles is `listFiles` of lib/shared/system/project-files.ts with its defaults; the error is what the TS throws.
func listFiles(fileSystem vfs.FS, directory string, known model.GitEntrySource) []string {
	files, err := system.ListFiles(fileSystem, directory, system.InventoryOptions{GitEntries: known})
	if err != nil {
		panic(err)
	}
	return files
}

// SourceSweepFiles: the JS fallback and the standalone reliability sweep use the same file selection. Keep complete
// lists only for folders visited by both sweeps. Package-specific lists still apply their own directory and symlink
// checks, but can share the raw Git listing of a whole-workspace sweep. `roots` is insertion ordered (the first one
// is the workspace). `known`, which may be nil, has the Git listings the check already made.
func SourceSweepFiles(fileSystem vfs.FS, scopes *jskit.Map[string, *LeftOutScope], roots *jskit.Set[string], known model.GitEntrySource) func(directory string) []string {
	rootList := roots.Values()
	if len(rootList) >= sharedListingRoots {
		return keptListing(sharedcore.WorkspacesWorkspaceFileInventory(fileSystem, commonFolder(rootList), true, known), scopes, roots)
	}
	if len(rootList) == 0 || rootList[0] == "" || scopes.Len() == 0 {
		return func(directory string) []string {
			return listFiles(fileSystem, directory, known)
		}
	}
	workspace := rootList[0]
	shareListing := roots.Len() == 1 && scopes.Len() > 1
	if shareListing {
		for _, scope := range scopes.Keys() {
			if !system.IsPathInsideOrEqual(workspace, scope) {
				shareListing = false
				break
			}
		}
	}
	return keptListing(sharedcore.WorkspacesWorkspaceFileInventory(fileSystem, workspace, shareListing, known), scopes, roots)
}

func keptListing(inventory sharedcore.WorkspaceFileInventory, scopes *jskit.Map[string, *LeftOutScope], roots *jskit.Set[string]) func(directory string) []string {
	listed := map[string][]string{}
	return func(directory string) []string {
		if previous, ok := listed[directory]; ok {
			return previous
		}
		files := inventory(directory, nil)
		if scopes.Has(directory) && roots.Has(directory) {
			listed[directory] = files
		}
		return files
	}
}

// A named config sweeps each folder that holds its sources, which can be hundreds, and listing a folder runs git
// twice. From this many on, one listing of the folder above them all is cheaper.
const sharedListingRoots = 8

// commonFolder is the deepest folder that contains every one of the folders.
func commonFolder(folders []string) string {
	common := folders[0]
	for _, folder := range folders[1:] {
		for !system.IsPathInsideOrEqual(common, folder) {
			parent := filepath.Dir(common)
			if parent == common {
				return common
			}
			common = parent
		}
	}
	return common
}

var javaScript = jsre.MustCompile(`\.[cm]?jsx?$`, "i")

// Tool configs such as eslint.config.js or .prettierrc.cjs are rarely in a tsconfig and hold no application code.
var toolConfig = jsre.MustCompile(`(?:^|/)(?:[^/]*\.config|\.[^/]*rc)\.[cm]?js$`, "i")

// IsJavaScriptToolConfig keeps tooling files out of both JavaScript fallback passes.
func IsJavaScriptToolConfig(file string) bool { return toolConfig.Test(file) }

const shownExamples = 3

// parseConfigHost is the host `ts.parseJsonConfigFileContent` gets in excludedBy: the scan's file system.
type parseConfigHost struct {
	fileSystem       vfs.FS
	currentDirectory string
}

func (host parseConfigHost) FS() vfs.FS                  { return host.fileSystem }
func (host parseConfigHost) GetCurrentDirectory() string { return host.currentDirectory }

// resolvePath is path.resolve(base, file) for an absolute base.
func resolvePath(base string, file string) string {
	file = system.NormalizeSlashes(file)
	if isAbsolutePath(file) {
		return path.Clean(file)
	}
	return path.Join(system.NormalizeSlashes(base), file)
}

// sameStemGroups are the JavaScript extensions, split so that no group holds two TypeScript chooses between: next to
// report.js it leaves report.jsx out of a file list, which is no `exclude` of the author.
var sameStemGroups = [][]string{{".js", ".cjs", ".mjs"}, {".jsx"}}

// ExcludedBy tells which JavaScript below the config's folder the author's own `exclude` leaves out. An `include`
// often names only TypeScript, so the excludes are resolved through a config that extends it.
func ExcludedBy(fileSystem vfs.FS, config string) func(filename string) bool {
	folder := dirname(system.NormalizeSlashes(config))
	canonical := func(filename string) string {
		resolved := resolvePath(folder, filename)
		if fileSystem.UseCaseSensitiveFileNames() {
			return resolved
		}
		return jskit.ToLowerCase(resolved)
	}
	kept := map[string]bool{}
	for _, extensions := range sameStemGroups {
		for _, file := range filesOfExtending(fileSystem, config, folder, extensions) {
			kept[canonical(file)] = true
		}
	}
	return func(filename string) bool {
		return system.IsPathInsideOrEqual(folder, filename) && !kept[canonical(filename)]
	}
}

// filesOfExtending are the files with these extensions that a config extending this one would include.
func filesOfExtending(fileSystem vfs.FS, config, folder string, extensions []string) []string {
	include := make([]any, 0, len(extensions))
	for _, extension := range extensions {
		include = append(include, "**/*"+extension)
	}
	compilerOptions := collections.NewOrderedMapWithSizeHint[string, any](1)
	compilerOptions.Set("allowJs", true)
	json := collections.NewOrderedMapWithSizeHint[string, any](4)
	json.Set("extends", "./"+path.Base(system.NormalizeSlashes(config)))
	json.Set("files", []any{})
	json.Set("include", include)
	json.Set("compilerOptions", compilerOptions)
	return tsoptions.ParseJsonConfigFileContent(
		json,
		parseConfigHost{fileSystem: fileSystem, currentDirectory: folder},
		folder,
		nil,
		path.Join(folder, "loadwise-left-out.json"),
		nil,
		nil,
		nil,
	).FileNames()
}

// UnscannedJavaScript: `isScanned` takes an absolute file name; `onlyFiles` (nil when undefined) limits the scan to
// eligible files in a scope; `filesIn` (nil for the default listFiles) lists a directory. Returns the absolute
// names to check, and a note to print once they are checked.
func UnscannedJavaScript(
	fileSystem vfs.FS,
	scopes *jskit.Map[string, *LeftOutScope],
	isScanned func(filename string) bool,
	onlyFiles func(scope, filename string) bool,
	filesIn func(directory string) []string,
) UnscannedJavaScriptResult {
	if filesIn == nil {
		filesIn = func(directory string) []string { return listFiles(fileSystem, directory, nil) }
	}
	toCheck := jskit.NewSet[string]()
	notes := []func(){}
	// Watch mode scans repeatedly, so each note prints once per process; this port prints once per call.
	notedScopes := map[string]bool{}
	for _, scope := range scopes.Keys() {
		leftOutScope, _ := scopes.Get(scope)
		// Listed names are relative to the scanned folder, so a `vendor/` above the project does not count.
		candidates := []string{}
		for _, file := range filesIn(scope) {
			if !javaScript.Test(file) || IsJavaScriptToolConfig(file) || sharedmisc.IsVendoredMinified(file) {
				continue
			}
			filename := resolvePath(scope, file)
			if !isScanned(filename) && (onlyFiles == nil || onlyFiles(scope, filename)) {
				candidates = append(candidates, filename)
			}
		}
		// Resolving inherited excludes walks the config's tree. TypeScript-only scopes need no walk.
		if len(candidates) == 0 {
			continue
		}
		exclusions := make([]func(filename string) bool, 0, len(leftOutScope.Configs))
		for _, config := range leftOutScope.Configs {
			exclusions = append(exclusions, ExcludedBy(fileSystem, config))
		}
		leftOut := []string{}
		for _, filename := range candidates {
			excluded := slices.ContainsFunc(exclusions, func(isExcluded func(filename string) bool) bool { return isExcluded(filename) })
			if !excluded {
				leftOut = append(leftOut, filename)
			}
		}
		if leftOutScope.ChecksLeftOut {
			for _, filename := range leftOut {
				toCheck.Add(filename)
			}
		}
		checked := leftOutScope.ChecksLeftOut
		scopeName := scope
		notes = append(notes, func() { noteLeftOutJavaScript(fileSystem, scopeName, leftOut, checked, notedScopes) })
	}
	return UnscannedJavaScriptResult{
		Files: toCheck.Values(),
		Note: func() {
			for _, note := range notes {
				note()
			}
		},
	}
}

func noteLeftOutJavaScript(fileSystem vfs.FS, scope string, filenames []string, checked bool, notedScopes map[string]bool) {
	// Watch mode scans repeatedly, so each note prints once per process.
	key := fmt.Sprintf("%s\x00%t", scope, checked)
	if len(filenames) == 0 || notedScopes[key] {
		return
	}
	notedScopes[key] = true
	relative := make([]string, 0, len(filenames))
	for _, filename := range filenames {
		relative = append(relative, system.RelativePosix(scope, filename))
	}
	folder := system.RelativePosix(rule.ScanOf(fileSystem).CurrentDirectory, scope)
	if folder == "" {
		folder = "."
	}
	shown := relative
	if len(shown) > shownExamples {
		shown = shown[:shownExamples]
	}
	examples := strings.Join(shown, ", ")
	if len(relative) > shownExamples {
		examples += ", ..."
	}
	files := fmt.Sprintf("%d JavaScript file(s) (%s)", len(filenames), examples)
	if checked {
		emitNote(fileSystem, "Note: the project config in "+folder+" does not set \"allowJs\", so "+files+" were checked with standalone "+
			"settings (ES2022, NodeNext). Set \"allowJs\": true or add a jsconfig.json beside the tsconfig.json to "+
			"check them with the project's settings.")
		return
	}
	emitNote(fileSystem, "Note: the performance and security checks skip "+files+" in "+folder+" because the project config does not "+
		"set \"allowJs\". Set \"allowJs\": true or add a jsconfig.json beside the tsconfig.json to check them.")
}

// emitNote is console.error: a note of a job's program goes through Node, which prints each distinct line once and in
// job order. TODO(F-scan-program): the scan's own file system has no note channel, so those notes go straight to stderr.
func emitNote(fileSystem vfs.FS, line string) {
	if program := rule.ProgramOfFS(fileSystem); program != nil {
		program.Note(line)
		return
	}
	observed.Stderr(line)
}
