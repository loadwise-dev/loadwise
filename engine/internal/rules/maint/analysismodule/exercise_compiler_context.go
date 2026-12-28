package analysismodule

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const (
	maxConfigs = 12
	noInputs   = 18003
)

var (
	configPattern        = jsre.MustCompile(`(?:^|\/)(?:tsconfig|jsconfig)(?:\.[^/]+)?\.json$`, "i")
	compilerCommand      = jsre.MustCompile(`(?:^|[\s;&|])tsc(?:\.cmd)?(?=\s|$)([^;&|\r\n]*)`, "gi")
	projectSelector      = jsre.MustCompile(`(?:^|\s)(?:-p|--project)(?:[=\s]+(?:"([^"]*)"|'([^']*)'|([^\s]+))|$)`, "gi")
	localProjectSelector = jsre.MustCompile(`^[\w .@/\\-]+$`, "")
	changesDirectory     = jsre.MustCompile(`(?:^|[\s;&|])(?:cd|pushd)\s`, "i")
)

// readInside returns ok=false for undefined: missing, linked outside the project, or non-regular evidence cannot
// justify contextual review.
func readInside(fileSystem vfs.FS, root string, file string, description string) (string, bool) {
	if !system.IsPathInsideOrEqual(root, platformResolve(file)) {
		return "", false
	}
	if !system.IsPathInsideOrEqual(root, fileSystem.Realpath(file)) {
		return "", false
	}
	text, err := system.ReadBoundedSource(fileSystem, file, description)
	if err != nil {
		return "", false
	}
	return text, true
}

// directoryEntries are the files and folders of one folder: `DirectoryEntries` of fix-project-membership.ts.
type directoryEntries = vfs.Entries

func compilerDirectories(root string, inventory []string) map[string]*directoryEntries {
	directories := map[string]*directoryEntries{system.FileKey(root): {Files: []string{}, Directories: []string{}}}
	var ensure func(directory string) *directoryEntries
	ensure = func(directory string) *directoryEntries {
		key := system.FileKey(directory)
		if existing, known := directories[key]; known {
			return existing
		}
		entries := &directoryEntries{Files: []string{}, Directories: []string{}}
		directories[key] = entries
		parent := ensure(platformDirname(directory))
		parent.Directories = append(parent.Directories, platformBasename(directory))
		return entries
	}
	for _, file := range inventory {
		absolute := platformJoin(root, file)
		entries := ensure(platformDirname(absolute))
		entries.Files = append(entries.Files, platformBasename(absolute))
	}
	return directories
}

// capturedSelector is the project path of one `-p` or `--project` match, whichever way it was quoted.
func capturedSelector(selector *jsre.Match) string {
	for _, group := range []int{1, 2, 3} {
		if captured, matched := selector.Group(group); matched {
			return captured
		}
	}
	return ""
}

// compilerProjectSelectors: an unquoted or quoted selector, or "" for a `-p` with no value.
func compilerProjectSelectors(command string) []string {
	selectors := []string{}
	for _, invocation := range compilerCommand.All(command) {
		arguments, _ := invocation.Group(1)
		for _, selector := range projectSelector.All(arguments) {
			selectors = append(selectors, capturedSelector(selector))
		}
	}
	return selectors
}

// isWin32Absolute is `path.win32.isAbsolute`.
func isWin32Absolute(text string) bool {
	if text == "" {
		return false
	}
	if text[0] == '/' || text[0] == '\\' {
		return true
	}
	return len(text) >= 3 && text[1] == ':' && (text[2] == '/' || text[2] == '\\') &&
		((text[0] >= 'a' && text[0] <= 'z') || (text[0] >= 'A' && text[0] <= 'Z'))
}

// localProjectPath returns ok=false for undefined; selector is "" for the omitted argument.
func localProjectPath(manifest string, selector string) (string, bool) {
	if selector == "" || !localProjectSelector.Test(selector) || isWin32Absolute(selector) {
		return "", false
	}
	relative := nodepath.Posix.Normalize(nodepath.Posix.Join(nodepath.Posix.Dirname(manifest), system.NormalizeSlashes(selector)))
	if relative != ".." && !strings.HasPrefix(relative, "../") {
		return relative, true
	}
	return "", false
}

// scriptCompilerProjects returns ok=false for undefined.
func scriptCompilerProjects(manifest string, scripts jsonObject, known *jskit.Set[string]) ([]string, bool) {
	projects := []string{}
	for _, value := range objectValues(scripts) {
		command, isString := value.(string)
		if !isString {
			continue
		}
		selectors := compilerProjectSelectors(command)
		if len(selectors) == 0 {
			continue
		}
		if changesDirectory.Test(command) {
			return nil, false
		}
		for _, selector := range selectors {
			target, found := localProjectPath(manifest, selector)
			if !found {
				return nil, false
			}
			directoryProject := nodepath.Posix.Join(target, "tsconfig.json")
			if known.Has(target) {
				projects = append(projects, target)
			} else if known.Has(directoryProject) {
				projects = append(projects, directoryProject)
			} else {
				return nil, false
			}
		}
	}
	return projects, true
}

// configuredCompilerProjects returns ok=false for undefined.
func configuredCompilerProjects(fileSystem vfs.FS, root string, inventory []string) ([]string, bool) {
	known := jskit.NewSet(inventory...)
	projects := jskit.NewSet[string]()
	for _, file := range inventory {
		if configPattern.Test(file) {
			projects.Add(file)
		}
	}
	for _, manifest := range inventory {
		if nodepath.Posix.Basename(manifest) != "package.json" {
			continue
		}
		absolute := platformJoin(root, manifest)
		text, readable := readInside(fileSystem, root, absolute, "Compiler project selectors")
		if !readable {
			return nil, false
		}
		config := parseConfigObject(absolute, text)
		scripts, hasScripts := config.Get("scripts")
		scriptObject, isObject := asJSONObject(scripts)
		if !hasScripts || !isObject {
			continue
		}
		targets, found := scriptCompilerProjects(manifest, scriptObject, known)
		if !found {
			return nil, false
		}
		for _, target := range targets {
			projects.Add(target)
		}
	}
	return projects.Values(), true
}

// exerciseFileSystem reads the compiler configuration the way the TypeScript host does: files only from inside the
// project, and folder listings only from the bounded inventory instead of the disk. A listing outside the project
// makes the capture incomplete.
type exerciseFileSystem struct {
	vfs.FS
	root        string
	directories map[string]*directoryEntries
	complete    *bool
}

func (host exerciseFileSystem) ReadFile(file string) (string, bool) {
	return readInside(host.FS, host.root, file, "Exercise compiler configuration")
}

func (host exerciseFileSystem) GetAccessibleEntries(folder string) vfs.Entries {
	if !system.IsPathInsideOrEqual(host.root, folder) {
		*host.complete = false
		return vfs.Entries{}
	}
	if entries, known := host.directories[system.FileKey(folder)]; known {
		return *entries
	}
	return vfs.Entries{}
}

func (host exerciseFileSystem) Realpath(file string) string {
	return system.FileKey(file)
}

// exerciseConfigHost is the tsoptions.ParseConfigHost over exerciseFileSystem.
type exerciseConfigHost struct {
	fileSystem vfs.FS
	root       string
}

func (host exerciseConfigHost) FS() vfs.FS {
	return host.fileSystem
}

func (host exerciseConfigHost) GetCurrentDirectory() string {
	return host.root
}

// compilerRoots returns ok=false for undefined.
func compilerRoots(fileSystem vfs.FS, root string, inventory []string) (*jskit.Set[string], bool) {
	configs, found := configuredCompilerProjects(fileSystem, root, inventory)
	if !found || len(configs) > maxConfigs {
		return nil, false
	}
	hasRootConfig := false
	for _, config := range configs {
		if config == "tsconfig.json" || config == "jsconfig.json" {
			hasRootConfig = true
		}
	}
	if !hasRootConfig {
		return nil, false
	}
	known := make([]string, len(configs))
	knownPaths := jskit.NewSet[string]()
	for index, config := range configs {
		known[index] = platformResolve(root, config)
		knownPaths.Add(system.FileKey(known[index]))
	}
	files := jskit.NewSet[string]()
	complete := true
	host := exerciseConfigHost{
		fileSystem: exerciseFileSystem{FS: fileSystem, root: root, directories: compilerDirectories(root, inventory), complete: &complete},
		root:       root,
	}
	for _, config := range known {
		parsed, _ := tsoptions.GetParsedCommandLineOfConfigFile(config, &core.CompilerOptions{}, nil, host, nil)
		tsconfig.Tolerate(parsed, config, host.FS(), host.GetCurrentDirectory())
		if !complete || parsed == nil {
			return nil, false
		}
		for _, diagnostic := range parsed.Errors {
			if diagnostic.Code() != noInputs {
				return nil, false
			}
		}
		for _, reference := range parsed.ProjectReferences() {
			if !knownPaths.Has(system.FileKey(core.ResolveProjectReferencePath(reference))) {
				return nil, false
			}
		}
		for _, filename := range parsed.FileNames() {
			files.Add(system.FileKey(filename))
		}
	}
	return files, true
}
