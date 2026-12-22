package workspace

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	planfiles "github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/cachedvfs"
)

// parsedConfig is the part of a ParsedCommandLine discovery reads. File and reference names are compiler paths, with
// forward slashes.
type parsedConfig struct {
	fileNames []string
	// literalCount is how many fileNames come first from `files`; the include globs only list files that exist.
	literalCount int
	references   []string
	allowsJs     bool
	errors       int
	// broken is set for a config with a syntax error, whose references are recovered guesses.
	broken bool
}

type configHost struct {
	fileSystem       vfs.FS
	currentDirectory string
}

func (host *configHost) FS() vfs.FS                  { return host.fileSystem }
func (host *configHost) GetCurrentDirectory() string { return host.currentDirectory }

// linkAwareFS answers Realpath from the parent's listing when the entry is no link, as Node's readConfigDirectory
// does: only the walk's starting folders and links need a file system lookup.
type linkAwareFS struct {
	vfs.FS
	directories *planfiles.Directories
	mutex       sync.Mutex
	reals       map[string]string
}

// plainEntry is whether the listing of parent names base as a directory or file that is no link.
func (fileSystem *linkAwareFS) plainEntry(parent, base string) bool {
	if plain, known := fileSystem.directories.PlainEntry(parent, base); known {
		return plain
	}
	entries := fileSystem.FS.GetAccessibleEntries(parent)
	_, linked := entries.Symlinks[base]
	return entries.Symlinks != nil && !linked && (slices.Contains(entries.Directories, base) || slices.Contains(entries.Files, base))
}

func (fileSystem *linkAwareFS) Realpath(path string) string {
	fileSystem.mutex.Lock()
	known, ok := fileSystem.reals[path]
	fileSystem.mutex.Unlock()
	if ok {
		return known
	}
	real := ""
	parent, base := tspath.GetDirectoryPath(path), tspath.GetBaseFileName(path)
	if parent != path && base != "" && !strings.ContainsAny(base, "/\\") && fileSystem.plainEntry(parent, base) {
		real = tspath.CombinePaths(fileSystem.Realpath(parent), base)
	}
	if real == "" {
		real = fileSystem.FS.Realpath(path)
	}
	fileSystem.mutex.Lock()
	fileSystem.reals[path] = real
	fileSystem.mutex.Unlock()
	return real
}

// configReader parses tsconfig.json and jsconfig.json files once per discovery; it is safe for concurrent use.
type configReader struct {
	host        *configHost
	mutex       sync.Mutex
	sourceLists map[string]*parsedConfig
	projects    map[string]*parsedConfig
	leftOut     map[string]map[string]bool
}

func newConfigReader(cwd string, directories *planfiles.Directories) *configReader {
	fileSystem := &linkAwareFS{FS: cachedvfs.From(planfiles.EntriesFS(observed.FS(), directories)), directories: directories,
		reals: map[string]string{}}
	return &configReader{
		host:        &configHost{fileSystem: fileSystem, currentDirectory: filepath.ToSlash(cwd)},
		sourceLists: map[string]*parsedConfig{},
		projects:    map[string]*parsedConfig{},
		leftOut:     map[string]map[string]bool{},
	}
}

// prefetchProjects parses the configs side by side; the visits then read them in order from the cache.
func (reader *configReader) prefetchProjects(configs []string) {
	work := make(chan string)
	var group sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), len(configs)) {
		group.Add(1)
		go func() {
			defer group.Done()
			for config := range work {
				// A config that fails here fails again, in order, when its visit parses it, where the failure is
				// reported: a panic that left this goroutine would end the process.
				func() {
					defer func() { _ = recover() }()
					reader.parseProjectConfig(config)
				}()
			}
		}()
	}
	for _, config := range configs {
		work <- config
	}
	close(work)
	group.Wait()
}

func componentExtensions() []tsoptions.FileExtensionInfo {
	extensions := make([]tsoptions.FileExtensionInfo, len(sharedmisc.ComponentExtensions))
	for index, extension := range sharedmisc.ComponentExtensions {
		extensions[index] = tsoptions.FileExtensionInfo{
			Extension:      extension.Extension,
			IsMixedContent: extension.IsMixedContent,
			ScriptKind:     core.ScriptKind(extension.ScriptKind),
		}
	}
	return extensions
}

func (reader *configReader) parse(filename string, extensions []tsoptions.FileExtensionInfo) (*parsedConfig, bool) {
	configFileName := tspath.GetNormalizedAbsolutePath(filepath.ToSlash(filename), reader.host.currentDirectory)
	text, readable := reader.host.fileSystem.ReadFile(configFileName)
	if !readable {
		if !reader.host.fileSystem.FileExists(configFileName) {
			return nil, false
		}
		// The scan reports a config that cannot be read, and takes its folder's default files.
		text = "{}"
	}
	configPath := tspath.ToPath(configFileName, reader.host.currentDirectory, reader.host.fileSystem.UseCaseSensitiveFileNames())
	parsed := tsoptions.ParseJsonSourceFileConfigFileContent(
		tsoptions.NewTsconfigSourceFileFromFilePath(configFileName, configPath, text),
		reader.host,
		tspath.GetDirectoryPath(configFileName),
		&core.CompilerOptions{},
		nil,
		configFileName,
		nil,
		extensions,
		nil,
	)
	return summarize(parsed), true
}

func summarize(parsed *tsoptions.ParsedCommandLine) *parsedConfig {
	options := parsed.CompilerOptions()
	allowsJs := options.AllowJs.IsTrue()
	if options.AllowJs == core.TSUnknown {
		allowsJs = options.CheckJs.IsTrue()
	}
	references := []string{}
	for _, reference := range parsed.ProjectReferences() {
		references = append(references, core.ResolveProjectReferencePath(reference))
	}
	return &parsedConfig{
		fileNames:    parsed.FileNames(),
		literalCount: len(parsed.LiteralFileNames()),
		references:   references,
		allowsJs:     allowsJs,
		errors:       len(parsed.Errors),
		broken:       len(parsed.ConfigFile.SourceFile.Diagnostics()) > 0,
	}
}

// readSourceList is readSourceList of cli-policy.ts: an uninstalled base config still leaves the include list
// readable, and an unreadable config is nil.
func (reader *configReader) readSourceList(config string) *parsedConfig {
	reader.mutex.Lock()
	known, ok := reader.sourceLists[config]
	reader.mutex.Unlock()
	if ok {
		return known
	}
	parsed, _ := reader.parse(config, nil)
	reader.mutex.Lock()
	reader.sourceLists[config] = parsed
	reader.mutex.Unlock()
	return parsed
}

// parseProjectConfig is lib/performance/project-host.ts parseProjectConfig, which also lists Vue and Svelte
// components; an unreadable config throws.
func (reader *configReader) parseProjectConfig(config string) *parsedConfig {
	reader.mutex.Lock()
	known, ok := reader.projects[config]
	reader.mutex.Unlock()
	if ok {
		return known
	}
	parsed, readable := reader.parse(config, componentExtensions())
	if !readable {
		throw("Cannot read file '" + config + "'.")
	}
	reader.mutex.Lock()
	reader.projects[config] = parsed
	reader.mutex.Unlock()
	return parsed
}

var javaScriptExtensions = []string{".js", ".jsx", ".cjs", ".mjs"}

// excludedBy is lib/performance/analysis/unscanned-javascript.ts excludedBy: the JavaScript under the config's folder
// that its own `exclude` leaves out.
func (reader *configReader) excludedBy(config string) func(filename string) bool {
	folder := filepath.Dir(config)
	kept, ok := reader.leftOut[config]
	if !ok {
		kept = map[string]bool{}
		include := make([]string, len(javaScriptExtensions))
		for index, extension := range javaScriptExtensions {
			include[index] = "**/*" + extension
		}
		text, _ := json.Marshal(map[string]any{
			"extends":         "./" + filepath.Base(config),
			"files":           []string{},
			"include":         include,
			"compilerOptions": map[string]any{"allowJs": true},
		})
		configFileName := filepath.ToSlash(joinPath(folder, "loadwise-left-out.json"))
		configPath := tspath.ToPath(configFileName, reader.host.currentDirectory, reader.host.fileSystem.UseCaseSensitiveFileNames())
		parsed := tsoptions.ParseJsonSourceFileConfigFileContent(
			tsoptions.NewTsconfigSourceFileFromFilePath(configFileName, configPath, string(text)),
			reader.host,
			filepath.ToSlash(folder),
			nil,
			nil,
			configFileName,
			nil,
			nil,
			nil,
		)
		for _, file := range parsed.FileNames() {
			kept[fileKey(filepath.Clean(file))] = true
		}
		reader.leftOut[config] = kept
	}
	return func(filename string) bool {
		return insideOrEqual(folder, filename) && !kept[fileKey(filepath.Clean(filename))]
	}
}
