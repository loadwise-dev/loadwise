// Port of lib/shared/analysis/sibling-configs.ts.
// Finds the tsconfig.json / jsconfig.json programs beside the scanned one, so a caller search can see callers that
// another config compiles. Probes stay inside the Git top level when there is one.
package requestnode

import (
	"encoding/json"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

var siblingConfigsCache = rule.NewKey[[]SiblingConfigEntry](unitID + ".siblingConfigs")

type siblingConfigListing struct {
	configPath string
	configKey  string
	options    *core.CompilerOptions
	fileNames  []string
	candidates []string
}

// A job may overlay its own source text. Share the name inventory only for identical file contents.
type siblingRecordKey struct {
	path string
	text string
}

var siblingRecords = rule.NewKey[*rule.Memo[siblingRecordKey, *siblingFileRecord]](unitID + ".siblingRecords")

// The engine supplies the scan scope explicitly through rule.Context, including during nested scans.
func WithSiblingConfigInventory[Result any](scan func() Result) Result {
	return scan()
}

var siblingProgramsCache = rule.NewKey[map[string]*compiler.Program](unitID + ".siblingPrograms")

func configSkipDir(name string) bool {
	switch name {
	case "node_modules", ".git", "dist", "build", "coverage", ".next", ".nuxt", ".turbo", "out", "tmp":
		return true
	}
	return false
}

type siblingFileRecord struct {
	FileName string
	Text     string
	Names    *jskit.Set[string]
}

type SiblingConfigEntry struct {
	ConfigPath string
	Options    *core.CompilerOptions
	FileNames  []string
	Files      []siblingFileRecord
}

// The rename search asks once per candidate function, so each program's list is filtered once.
var projectSourcesCache = rule.NewKey[[]*ast.SourceFile](unitID + ".projectSources")
var siblingDependencyPattern = jsre.MustCompile(`[\\/]node_modules[\\/]`, "i")
var siblingDeclarationPattern = jsre.MustCompile(`\.d\.[cm]?ts$`, "i")

func isProjectSourceCandidate(source *ast.SourceFile) bool {
	return !source.IsDeclarationFile && coresyntaxast.IsSourceInput(source.FileName()) && !siblingDependencyPattern.Test(source.FileName())
}

func ProjectSources(context *rule.Context) []*ast.SourceFile {
	if context.Program == nil || context.Program.TS == nil {
		return nil
	}
	return projectSourcesCache.InProgram(context.Program, func() []*ast.SourceFile {
		var sources []*ast.SourceFile
		// The native adapter lists the source inputs outside node_modules through getToolingSourceFiles.
		for _, source := range context.Program.TS.SourceFiles() {
			if isProjectSourceCandidate(source) && !IsTestSource(context.FS(), source.FileName()) {
				sources = append(sources, source)
			}
		}
		return sources
	})
}

func resolvePath(context *rule.Context, fileName string) string {
	return tspath.GetNormalizedAbsolutePath(fileName, context.Scan.CurrentDirectory)
}

// File ownership folds case only on Windows. Keep the original spelling for paths used in inventory keys.
func fileKey(context *rule.Context, fileName string) string {
	return system.FileKey(resolvePath(context, fileName))
}

func siblingPathExists(fileSystem vfs.FS, path string) bool {
	return fileSystem.FileExists(path) || fileSystem.DirectoryExists(path)
}

func hasWorkspaceMarker(fileSystem vfs.FS, dir string) bool {
	if siblingPathExists(fileSystem, tspath.CombinePaths(dir, "pnpm-workspace.yaml")) || siblingPathExists(fileSystem, tspath.CombinePaths(dir, "lerna.json")) {
		return true
	}
	pkgPath := tspath.CombinePaths(dir, "package.json")
	if !siblingPathExists(fileSystem, pkgPath) {
		return false
	}
	text, ok := fileSystem.ReadFile(pkgPath)
	var pkg map[string]any
	if !ok || json.Unmarshal([]byte(text), &pkg) != nil {
		return false
	}
	switch workspaces := pkg["workspaces"].(type) {
	case nil:
		return false
	case bool:
		return workspaces
	case float64:
		return workspaces != 0
	case string:
		return workspaces != ""
	default:
		return true
	}
}

func findGitRoot(context *rule.Context, startDir string) string {
	for current := resolvePath(context, startDir); ; current = tspath.GetDirectoryPath(current) {
		if siblingPathExists(context.FS(), tspath.CombinePaths(current, ".git")) {
			return current
		}
		if tspath.GetDirectoryPath(current) == current {
			return ""
		}
	}
}

// Probes stop at the Git top level: the scan cache keys only the repository, and a source or config read above
// it keeps the report from being stored.
func findRepoRoot(context *rule.Context, startDir string) string {
	if gitRoot := findGitRoot(context, startDir); gitRoot != "" {
		return gitRoot
	}
	current := resolvePath(context, startDir)
	fallback := current
	for {
		if hasWorkspaceMarker(context.FS(), current) {
			fallback = current
		}
		parent := tspath.GetDirectoryPath(current)
		if parent == current {
			return fallback
		}
		current = parent
	}
}

func findConfigDir(context *rule.Context, anchor *ast.Node) string {
	if configPath := context.Program.Options.ConfigFilePath; configPath != "" {
		return tspath.GetDirectoryPath(resolvePath(context, configPath))
	}
	var startFile string
	if anchor != nil {
		startFile = ast.GetSourceFileOfNode(anchor).FileName()
	} else if sources := ProjectSources(context); len(sources) > 0 {
		startFile = sources[0].FileName()
	}
	if startFile == "" || !siblingPathExists(context.FS(), startFile) {
		return ""
	}
	current := tspath.GetDirectoryPath(resolvePath(context, startFile))
	gitRoot := findGitRoot(context, current)
	for {
		if siblingPathExists(context.FS(), tspath.CombinePaths(current, "tsconfig.json")) || siblingPathExists(context.FS(), tspath.CombinePaths(current, "jsconfig.json")) {
			return current
		}
		parent := tspath.GetDirectoryPath(current)
		if parent == current || current == gitRoot {
			return ""
		}
		current = parent
	}
}

func scanConfigDir(context *rule.Context, dir, ownConfigKey string, stack, configs *[]string) {
	entries := context.FS().GetAccessibleEntries(dir)
	for _, name := range entries.Directories {
		if _, symlink := entries.Symlinks[name]; symlink || configSkipDir(name) {
			continue
		}
		*stack = append(*stack, tspath.CombinePaths(dir, name))
	}
	for _, name := range entries.Files {
		if _, symlink := entries.Symlinks[name]; symlink || (name != "tsconfig.json" && name != "jsconfig.json") {
			continue
		}
		fullPath := tspath.CombinePaths(dir, name)
		if fileKey(context, fullPath) != ownConfigKey {
			*configs = append(*configs, fullPath)
		}
	}
}

func discoverSiblingConfigPaths(context *rule.Context, root, ownConfigKey string) []string {
	var configs []string
	stack := []string{root}
	for len(stack) > 0 {
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if dir != "" {
			scanConfigDir(context, dir, ownConfigKey, &stack, &configs)
		}
	}
	return configs
}

// Every config under the repository with its non-test, non-declaration sources, in discovery order.
// Keep discovery under siblingConfigsCache so each job records its own reads and directory listings.
func siblingConfigListings(context *rule.Context, repoRoot string) []siblingConfigListing {
	var listings []siblingConfigListing
	host := context.Program.TS.Host()
	for _, configPath := range discoverSiblingConfigPaths(context, repoRoot, "") {
		text, ok := context.FS().ReadFile(configPath)
		if !ok {
			continue
		}
		path := tspath.ToPath(configPath, context.Scan.CurrentDirectory, context.FS().UseCaseSensitiveFileNames())
		config, diagnostics := tsoptions.ParseConfigFileTextToJson(configPath, path, text)
		if len(diagnostics) != 0 || config == nil {
			continue
		}
		// The file name applies jsconfig.json defaults, such as including JavaScript without allowJs.
		parsed := tsoptions.ParseJsonConfigFileContent(config, host, tspath.GetDirectoryPath(configPath), nil, configPath, nil, nil, nil)
		var candidates []string
		for _, fileName := range parsed.FileNames() {
			if !siblingDeclarationPattern.Test(fileName) && !siblingDependencyPattern.Test(fileName) && !IsTestSource(context.FS(), fileName) {
				candidates = append(candidates, fileName)
			}
		}
		listings = append(listings, siblingConfigListing{
			configPath: configPath, configKey: fileKey(context, configPath), options: parsed.CompilerOptions(),
			fileNames: parsed.FileNames(), candidates: candidates,
		})
	}
	return listings
}

// readSiblingFileRecord is siblingFileRecord in TypeScript, which shares its name with the record type in Go.
func readSiblingFileRecord(context *rule.Context, fileName string) *siblingFileRecord {
	text, ok := context.FS().ReadFile(fileName)
	if !ok {
		// Ignore unreadable files in sibling configs.
		return nil
	}
	record := callerFileRecord(context, fileName, text)
	if record.FileName != fileName {
		// The sibling program looks up its own spelling of a path shared with another program.
		return &siblingFileRecord{FileName: fileName, Text: text, Names: record.Names}
	}
	return record
}

func projectCallerNames(context *rule.Context, source *ast.SourceFile) *jskit.Set[string] {
	if context.Scan.ProgramCount < 2 {
		return sharedmisc.CallerNames(source.FileName(), source.Text())
	}
	return callerFileRecord(context, source.FileName(), source.Text()).Names
}

// Project and sibling programs share only the immutable text inventory. Each indexes its own syntax trees.
func callerFileRecord(context *rule.Context, fileName, text string) *siblingFileRecord {
	records := siblingRecords.InScan(context.Scan, func() *rule.Memo[siblingRecordKey, *siblingFileRecord] {
		return &rule.Memo[siblingRecordKey, *siblingFileRecord]{}
	})
	key := siblingRecordKey{path: resolvePath(context, fileName), text: text}
	return records.Get(key, func() *siblingFileRecord {
		return &siblingFileRecord{FileName: key.path, Text: text, Names: sharedmisc.CallerNames(key.path, text)}
	})
}

func siblingConfigs(context *rule.Context, anchor *ast.Node) []SiblingConfigEntry {
	return siblingConfigsCache.InProgram(context.Program, func() []SiblingConfigEntry {
		entries := siblingConfigsFrom(context, anchor)
		if context.Program.Options.ConfigFilePath == "" {
			// Without a config, the first anchor's folder decides where the search starts.
			var decided strings.Builder
			for _, entry := range entries {
				decided.WriteString(entry.ConfigPath + "\n")
			}
			context.Program.Decide(unitID+".siblingConfigs", decided.String())
		}
		return entries
	})
}

func siblingConfigsFrom(context *rule.Context, anchor *ast.Node) []SiblingConfigEntry {
	configDir := findConfigDir(context, anchor)
	if configDir == "" {
		return nil
	}
	ownKey := ""
	if rawOwn := context.Program.Options.ConfigFilePath; rawOwn != "" {
		ownKey = fileKey(context, rawOwn)
	}
	// A file belongs to this program, or else to the first sibling config that lists it.
	seenFileKeys := map[string]bool{}
	for _, source := range ProjectSources(context) {
		seenFileKeys[fileKey(context, source.FileName())] = true
	}
	var entries []SiblingConfigEntry
	for _, listing := range siblingConfigListings(context, findRepoRoot(context, configDir)) {
		if listing.configKey == ownKey {
			continue
		}
		var files []siblingFileRecord
		for _, fileName := range listing.candidates {
			key := fileKey(context, fileName)
			if seenFileKeys[key] {
				continue
			}
			seenFileKeys[key] = true
			if record := readSiblingFileRecord(context, fileName); record != nil {
				files = append(files, *record)
			}
		}
		if len(files) > 0 {
			entries = append(entries, SiblingConfigEntry{
				ConfigPath: listing.configPath, Options: listing.options, FileNames: listing.fileNames, Files: files,
			})
		}
	}
	return entries
}

func siblingProgramFor(context *rule.Context, entry SiblingConfigEntry) *compiler.Program {
	byConfig := siblingProgramsCache.InProgram(context.Program, func() map[string]*compiler.Program {
		return map[string]*compiler.Program{}
	})
	key := fileKey(context, entry.ConfigPath)
	sibling := byConfig[key]
	if sibling == nil {
		host := compiler.NewCompilerHost(context.Scan.CurrentDirectory, context.FS(), context.Program.TS.Host().DefaultLibraryPath(), nil, nil)
		config := tsoptions.NewParsedCommandLine(entry.Options, entry.FileNames, tspath.ComparePathsOptions{
			UseCaseSensitiveFileNames: context.FS().UseCaseSensitiveFileNames(), CurrentDirectory: context.Scan.CurrentDirectory,
		})
		sibling = compiler.NewProgram(compiler.ProgramOptions{Config: config, Host: host, SingleThreaded: core.TSTrue})
		sibling.BindSourceFiles()
		byConfig[key] = sibling
	}
	return sibling
}
