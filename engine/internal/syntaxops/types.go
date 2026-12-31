package syntaxops

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	loadwiseconfig "github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/diagnostics"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// What a fix would add to the semantic errors of the files it edits, and of the files importing one that lost an
// export.

const (
	maxScannedFiles     = 5000
	maxCheckedImporters = 200
)

// A private declaration, a renamed export or removal of the last module marker also breaks importers.
var importResolutionCodes = map[int32]bool{2305: true, 2306: true, 2307: true, 2459: true, 2460: true, 2614: true, 2724: true}

var typescriptFile = regexp.MustCompile(`(?i)\.[cm]?tsx?$`)

type textFile struct {
	File string  `json:"file"`
	Text *string `json:"text"`
}

type typesInput struct {
	Directory  string     `json:"directory"`
	Originals  []textFile `json:"originals"`
	Candidates []textFile `json:"candidates"`
	// Run names one fix run, whose files on disk do not change: what was loaded for it is kept for its next requests.
	Run string `json:"run"`
}

type refusal struct {
	File       string `json:"file"`
	Diagnostic string `json:"diagnostic"`
}

type uncheckedFile struct {
	File   string `json:"file"`
	Reason string `json:"reason"`
}

type typesResult struct {
	Refusals  []refusal       `json:"refusals"`
	Unchecked []uncheckedFile `json:"unchecked"`
}

// fixRun is what one run keeps between requests. Requests of a session run one after another.
type fixRun struct {
	id      string
	disk    *diskFS
	sources sourceCache
	configs map[string]*tsoptions.ParsedCommandLine
	owners  map[string]string
	// baselines holds the latest program over the original texts of each config.
	baselines map[string]*baseline
}

// The cached compiler state is mutable. Keep the lock through the trial, not
// just the lookup, since a trial updates ownership and baseline maps.
var (
	runMutex  sync.Mutex
	latestRun *fixRun
)

func releaseRun() {
	runMutex.Lock()
	latestRun = nil
	runMutex.Unlock()
}

func newFixRun(id string) *fixRun {
	return &fixRun{
		id: id, disk: newDiskFS(), configs: map[string]*tsoptions.ParsedCommandLine{}, owners: map[string]string{},
		baselines: map[string]*baseline{},
	}
}

// runNamed is the state of the run, kept only while the same run asks again.
func runNamed(id string) *fixRun {
	if id == "" {
		latestRun = nil
		return newFixRun(id)
	}
	if latestRun == nil || latestRun.id != id {
		latestRun = newFixRun(id)
	}
	return latestRun
}

type baseline struct {
	originals map[string]*string
	program   *compiler.Program
	importers *importerIndex
}

// normalized is the compiler's spelling of a path. Every path a request names is absolute.
func normalized(file string) string {
	return tspath.NormalizePath(file)
}

func (run *fixRun) key(file string) tspath.Path {
	return tspath.ToPath(normalized(file), "", run.disk.UseCaseSensitiveFileNames())
}

// findTsConfig returns the nearest tsconfig.json, stopping at the Git repository root so an unrelated parent config
// never claims an independent repository.
func (run *fixRun) findTsConfig(directory string) (found string, hitGitRoot bool) {
	current := filepath.Clean(directory)
	for {
		if sharedcore.IsTempRoot(run.disk, current) {
			return "", false
		}
		candidate := filepath.Join(current, "tsconfig.json")
		if sharedcore.SafeExists(run.disk, candidate) {
			return candidate, false
		}
		if sharedcore.SafeExists(run.disk, filepath.Join(current, ".git")) {
			return "", true
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", false
		}
		current = parent
	}
}

// config is the parsed tsconfig, nil for one that cannot be read or is not valid JSON.
func (run *fixRun) config(path string) *tsoptions.ParsedCommandLine {
	if parsed, cached := run.configs[path]; cached {
		return parsed
	}
	var parsed *tsoptions.ParsedCommandLine
	fileName := normalized(path)
	if text, ok := run.disk.ReadFile(fileName); ok {
		if _, errors := tsoptions.ParseConfigFileTextToJson(fileName, run.key(path), text); len(errors) == 0 {
			configHost := newHost(newOverlayFS(run.disk, nil), tspath.GetDirectoryPath(fileName), &run.sources)
			parsed, _ = tsoptions.GetParsedCommandLineOfConfigFile(fileName, &core.CompilerOptions{}, nil, configHost, nil)
			loadwiseconfig.Tolerate(parsed, fileName, configHost.FS(), tspath.GetDirectoryPath(fileName))
		}
	}
	run.configs[path] = parsed
	return parsed
}

func (run *fixRun) lists(parsed *tsoptions.ParsedCommandLine, file string) bool {
	key := run.key(file)
	return slices.ContainsFunc(parsed.ParsedConfig.FileNames, func(name string) bool { return run.key(name) == key })
}

// listingConfig is the config itself or a project it references, at any depth, whose files include the file.
func (run *fixRun) listingConfig(path, file string, visited map[string]bool) string {
	if visited[path] {
		return ""
	}
	visited[path] = true
	parsed := run.config(path)
	if parsed == nil {
		return ""
	}
	if run.lists(parsed, file) {
		return path
	}
	for _, reference := range parsed.ParsedConfig.ProjectReferences {
		if owner := run.listingConfig(core.ResolveProjectReferencePath(reference), file, visited); owner != "" {
			return owner
		}
	}
	return ""
}

// gateConfig is the config that type-checks the file: a solution-style tsconfig has no options of its own, so the
// referenced config listing the file does. "" when no config lists it.
func (run *fixRun) gateConfig(path, file string) string {
	key := path + "\x00" + string(run.key(file))
	if owner, cached := run.owners[key]; cached {
		return owner
	}
	owner := path
	if parsed := run.config(path); parsed != nil && len(parsed.ParsedConfig.ProjectReferences) > 0 {
		owner = run.listingConfig(path, file, map[string]bool{})
		if owner == "" && len(parsed.ParsedConfig.FileNames) > 0 {
			owner = path
		}
	}
	run.owners[key] = owner
	return owner
}

// programConfig is the config as fix-typecheck gives it to ts.createProgram: root names and options only, with the
// TypeScript files of the overrides added as roots.
func (run *fixRun) programConfig(path string, overrides map[string]*string) (*tsoptions.ParsedCommandLine, string) {
	parsed := run.config(path)
	if parsed == nil {
		return nil, ""
	}
	directory := tspath.GetDirectoryPath(normalized(path))
	var roots []string
	seen := map[tspath.Path]bool{}
	add := func(file string) {
		if key := run.key(file); !seen[key] {
			seen[key] = true
			roots = append(roots, normalized(file))
		}
	}
	for _, name := range parsed.ParsedConfig.FileNames {
		add(name)
	}
	for _, file := range slices.Sorted(maps.Keys(overrides)) {
		if overrides[file] != nil && typescriptFile.MatchString(file) {
			add(file)
		}
	}
	options := parsed.ParsedConfig.CompilerOptions.Clone()
	engine.WithoutBaseURL(options)
	config := tsoptions.NewParsedCommandLine(options, roots, tspath.ComparePathsOptions{
		UseCaseSensitiveFileNames: run.disk.UseCaseSensitiveFileNames(), CurrentDirectory: directory,
	})
	config.ConfigFile = parsed.ConfigFile
	return config, directory
}

func (run *fixRun) newProgram(path string, overrides map[string]*string) *compiler.Program {
	config, directory := run.programConfig(path, overrides)
	if config == nil {
		return nil
	}
	return newProgram(config, newHost(newOverlayFS(run.disk, overrides), directory, &run.sources))
}

// differences are the overrides that make a program differ from one over the disk: a changed or removed text, and a
// file the config does not list, which an override adds as a root.
func (run *fixRun) differences(path string, overrides map[string]*string) map[string]*string {
	parsed := run.config(path)
	listed := map[tspath.Path]bool{}
	if parsed != nil {
		for _, name := range parsed.ParsedConfig.FileNames {
			listed[run.key(name)] = true
		}
	}
	different := map[string]*string{}
	for file, text := range overrides {
		onDisk, exists := run.disk.ReadFile(normalized(file))
		if text == nil && !exists || text != nil && exists && *text == onDisk && listed[run.key(file)] {
			continue
		}
		different[file] = text
	}
	return different
}

// derive is the program over the wanted overrides. It reuses the file list and module resolution of a program over
// other overrides when only the text of its files differs, in ways that keep their imports, which UpdateProgram
// verifies; reused says whether that held, and otherwise the program is built.
func (run *fixRun) derive(path string, from *compiler.Program, fromOverrides, wanted map[string]*string) (program *compiler.Program, reused bool) {
	// A file only the earlier overrides changed must read as on disk again, which an update does not do.
	for file := range fromOverrides {
		if _, kept := wanted[file]; !kept {
			return run.newProgram(path, wanted), false
		}
	}
	var changed []tspath.Path
	for _, file := range slices.Sorted(maps.Keys(wanted)) {
		source := from.GetSourceFile(normalized(file))
		if source == nil || wanted[file] == nil {
			return run.newProgram(path, wanted), false
		}
		if source.Text() != *wanted[file] {
			changed = append(changed, source.Path())
		}
	}
	program = from
	updateHost := newHost(newOverlayFS(run.disk, wanted), from.Host().GetCurrentDirectory(), &run.sources)
	for _, file := range changed {
		// A rebuilt program already reads every override, and was built from roots that hold them.
		updated, _, kept := program.UpdateProgram(file, updateHost, nil)
		if !kept {
			return updated, false
		}
		program = updated
	}
	return program, true
}

func (run *fixRun) baseline(path string, originals map[string]*string) *baseline {
	sameText := func(left, right *string) bool {
		return left == right || left != nil && right != nil && *left == *right
	}
	wanted := run.differences(path, originals)
	previous := run.baselines[path]
	if previous != nil && maps.EqualFunc(previous.originals, wanted, sameText) {
		return previous
	}
	found := &baseline{originals: wanted}
	if previous != nil {
		var reused bool
		found.program, reused = run.derive(path, previous.program, previous.originals, wanted)
		if reused {
			found.importers = previous.importers
		}
	} else {
		found.program = run.newProgram(path, wanted)
	}
	if found.program == nil {
		return nil
	}
	run.baselines[path] = found
	return found
}

// errorCounts counts a file's semantic errors by code and message.
func errorCounts(program *compiler.Program, file string, codes map[int32]bool) (map[string]int, []string) {
	counts := map[string]int{}
	var order []string
	source := program.GetSourceFile(normalized(file))
	if source == nil {
		return counts, order
	}
	for _, diagnostic := range program.GetSemanticDiagnostics(context.Background(), source) {
		if diagnostic.Category() != diagnostics.CategoryError || codes != nil && !codes[diagnostic.Code()] {
			continue
		}
		key := fmt.Sprintf("TS%d: %s", diagnostic.Code(), flattened(diagnostic))
		if counts[key] == 0 {
			order = append(order, key)
		}
		counts[key]++
	}
	return counts, order
}

func firstNewError(before, after *compiler.Program, file string, codes map[int32]bool) string {
	beforeCounts, _ := errorCounts(before, file, codes)
	afterCounts, order := errorCounts(after, file, codes)
	for _, key := range order {
		if afterCounts[key] > beforeCounts[key] {
			return key
		}
	}
	return ""
}

func exportNames(program *compiler.Program, file string) map[string]bool {
	names := map[string]bool{}
	source := program.GetSourceFile(normalized(file))
	if source == nil {
		return names
	}
	typeChecker, release := program.GetTypeChecker(context.Background())
	defer release()
	if module := typeChecker.GetSymbolAtLocation(source.AsNode()); module != nil {
		for _, symbol := range typeChecker.GetExportsOfModule(module) {
			names[symbol.Name] = true
		}
	}
	return names
}

func lostAnExport(before, after *compiler.Program, file string) bool {
	afterNames := exportNames(after, file)
	for name := range exportNames(before, file) {
		if !afterNames[name] {
			return true
		}
	}
	return false
}

type importer struct {
	fileName string
	key      tspath.Path
}

type importerIndex struct {
	byTarget map[tspath.Path][]importer
	// The program has more source files than the scan visits.
	truncated bool
}

// importerIndexOf reuses the program's own resolution, including its import mode and package exports.
func (run *fixRun) importerIndexOf(before *baseline) *importerIndex {
	if before.importers != nil {
		return before.importers
	}
	program := before.program
	index := &importerIndex{byTarget: map[tspath.Path][]importer{}}
	scanned := 0
	for _, source := range program.GetSourceFiles() {
		if source.IsDeclarationFile || program.IsSourceFileFromExternalLibrary(source) {
			continue
		}
		if scanned++; scanned > maxScannedFiles {
			index.truncated = true
			break
		}
		from := importer{source.FileName(), run.key(source.FileName())}
		seen := map[tspath.Path]bool{}
		for _, specifier := range source.Imports() {
			target := importTarget(program, source, specifier)
			if target == nil {
				continue
			}
			if key := run.key(target.FileName()); !seen[key] {
				seen[key] = true
				index.byTarget[key] = append(index.byTarget[key], from)
			}
		}
	}
	before.importers = index
	return index
}

func importTarget(program *compiler.Program, source *ast.SourceFile, specifier *ast.Node) *ast.SourceFile {
	mode := program.GetModeForUsageLocation(source, specifier)
	resolved := program.GetResolvedModule(source, specifier.Text(), mode)
	if resolved == nil || !resolved.IsResolved() {
		return nil
	}
	target := program.GetSourceFile(resolved.ResolvedFileName)
	if target == nil || program.IsSourceFileFromExternalLibrary(target) {
		return nil
	}
	return target
}

// uncheckedReasons keeps the order files were first reported in, with the latest reason of each.
type uncheckedReasons struct {
	files   []string
	reasons map[string]string
}

func (unchecked *uncheckedReasons) set(file, reason string) {
	if _, known := unchecked.reasons[file]; !known {
		unchecked.files = append(unchecked.files, file)
	}
	unchecked.reasons[file] = reason
}

// configTrial is the type check of the edits to the files of one config.
type configTrial struct {
	path   string
	before *baseline
	after  *compiler.Program
	edited map[tspath.Path]bool
}

// firstNewImporterError: a removed export breaks the files that import it, not the edited file itself.
func (run *fixRun) firstNewImporterError(trial configTrial, file string, unchecked *uncheckedReasons) string {
	before, after := trial.before, trial.after
	if !lostAnExport(before.program, after, file) {
		return ""
	}
	// The owning program does not include downstream projects that may reference this composite project.
	if parsed := run.config(trial.path); parsed.ParsedConfig.CompilerOptions.Composite == core.TSTrue {
		unchecked.set(file, fmt.Sprintf("imports of %s in referencing projects were not checked", file))
	}
	// The before-program outlives each trial, so its index is reused; edited files are skipped and the others import
	// the same files in both programs.
	editedKey := run.key(file)
	index := run.importerIndexOf(before)
	var importers []string
	for _, candidate := range index.byTarget[editedKey] {
		if candidate.key != editedKey && !trial.edited[candidate.key] {
			importers = append(importers, candidate.fileName)
		}
	}
	if index.truncated || len(importers) > maxCheckedImporters {
		unchecked.set(file, fmt.Sprintf("not every file importing %s was checked, since the project is too large to scan fully", file))
	}
	for _, name := range importers[:min(len(importers), maxCheckedImporters)] {
		if diagnostic := firstNewError(before.program, after, name, importResolutionCodes); diagnostic != "" {
			return fmt.Sprintf("%s, reported in importing file %s", diagnostic, name)
		}
	}
	return ""
}

func byFile(files []textFile) map[string]*string {
	texts := make(map[string]*string, len(files))
	for _, file := range files {
		texts[file.File] = file.Text
	}
	return texts
}

// filesByConfig groups the edited TypeScript files by the config that type-checks each, in their given order.
func (run *fixRun) filesByConfig(input typesInput, unchecked *uncheckedReasons) ([]string, map[string][]string) {
	var configs []string
	files := map[string][]string{}
	for _, candidate := range input.Candidates {
		file := candidate.File
		if !typescriptFile.MatchString(file) {
			continue
		}
		found, hitGitRoot := run.findTsConfig(filepath.Dir(file))
		if found == "" && !hitGitRoot {
			found, _ = run.findTsConfig(input.Directory)
		}
		if found == "" {
			unchecked.set(file, "no tsconfig.json found for "+file)
			continue
		}
		owner := run.gateConfig(found, file)
		if owner == "" {
			unchecked.set(file, fmt.Sprintf("no project referenced by %s includes %s", found, file))
			continue
		}
		if files[owner] == nil {
			configs = append(configs, owner)
		}
		files[owner] = append(files[owner], file)
	}
	return configs, files
}

func types(input typesInput) (any, error) {
	runMutex.Lock()
	defer runMutex.Unlock()
	run := runNamed(input.Run)
	originals, candidates := byFile(input.Originals), byFile(input.Candidates)
	unchecked := &uncheckedReasons{reasons: map[string]string{}}
	result := typesResult{Refusals: []refusal{}, Unchecked: []uncheckedFile{}}
	configs, files := run.filesByConfig(input, unchecked)
	for _, path := range configs {
		before := run.baseline(path, originals)
		if before == nil {
			for _, file := range files[path] {
				unchecked.set(file, "could not create a TypeScript program from "+path)
			}
			continue
		}
		after, _ := run.derive(path, before.program, before.originals, run.differences(path, candidates))
		edited := map[tspath.Path]bool{}
		for file := range candidates {
			edited[run.key(file)] = true
		}
		for _, file := range files[path] {
			diagnostic := firstNewError(before.program, after, file, nil)
			original := originals[file]
			if diagnostic == "" && (original == nil || candidates[file] == nil || *candidates[file] != *original) {
				trial := configTrial{path: path, before: before, after: after, edited: edited}
				diagnostic = run.firstNewImporterError(trial, file, unchecked)
			}
			if diagnostic != "" {
				result.Refusals = append(result.Refusals, refusal{file, diagnostic})
			}
		}
	}
	for _, file := range unchecked.files {
		result.Unchecked = append(result.Unchecked, uncheckedFile{file, unchecked.reasons[file]})
	}
	return result, nil
}
