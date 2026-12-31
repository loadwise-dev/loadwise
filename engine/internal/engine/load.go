package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

var (
	sourceInputPattern = regexp.MustCompile(`(?i)\.[cm]?[jt]sx?$`)
	declarationPattern = regexp.MustCompile(`(?i)\.d\.[cm]?ts$`)
)

// isSourceInput reports whether a file is one the scan analyzes.
func isSourceInput(fileName string) bool {
	return sourceInputPattern.MatchString(fileName) && !declarationPattern.MatchString(fileName)
}

// loadedProgram is one planned program, parsed and bound, with the checker its analysis uses.
type loadedProgram struct {
	job     *protocol.Job
	program *rule.Program
	fs      *jobFS
	// host built the program; the forks that check its shards (program_shards.go) read through it.
	host     *programHost
	release  func()
	configMs float64
	buildMs  float64
	bindMs   float64
}

func milliseconds(duration time.Duration) float64 {
	return float64(duration.Microseconds()) / 1000
}

func normalizeJob(job *protocol.Job) {
	for index, root := range job.Roots {
		job.Roots[index] = tspath.NormalizeSlashes(root)
	}
	for index, input := range job.Inputs {
		job.Inputs[index] = tspath.NormalizeSlashes(input)
	}
	job.Config = tspath.NormalizeSlashes(job.Config)
	for index := range job.WorkspacePackages {
		job.WorkspacePackages[index][1] = tspath.NormalizeSlashes(job.WorkspacePackages[index][1])
	}
}

func plannedNumber(job *protocol.Job, name string) (int, bool) {
	var value int
	raw, ok := job.Settings[name]
	return value, ok && json.Unmarshal(raw, &value) == nil
}

func plannedFlag(job *protocol.Job, name string) bool {
	var value bool
	raw, ok := job.Settings[name]
	return ok && json.Unmarshal(raw, &value) == nil && value
}

// standaloneOptions are the settings of the planner's config-less sweep.
func standaloneOptions(job *protocol.Job) *core.CompilerOptions {
	options := &core.CompilerOptions{
		Target:       core.ScriptTargetES2022,
		Module:       core.ModuleKindNodeNext,
		AllowJs:      core.TSTrue,
		CheckJs:      core.TSFalse,
		SkipLibCheck: core.TSTrue,
		Jsx:          core.JsxEmitPreserve,
		// analysisOptions, which the planner adds to every program's settings.
		NoEmit: core.TSTrue,
	}
	if plannedFlag(job, "strictNullChecks") {
		options.StrictNullChecks = core.TSTrue
	}
	return options
}

// applyPlannedSettings carries over what the planner changes after it parsed the config: the JSX fallback of a config
// whose base is not installed (optionsWithFallbackJsx), the emit-only options it deletes so that their checks cannot
// stop the scan (withoutEmitOptions) and analysisOptions. A `baseUrl` becomes the `paths` TypeScript 6 resolves it as.
func (host *programHost) applyPlannedSettings(job *protocol.Job, options *core.CompilerOptions) {
	if jsx, ok := plannedNumber(job, "jsx"); ok && options.Jsx == core.JsxEmitNone {
		options.Jsx = core.JsxEmit(jsx)
	}
	withoutEmitOptions(options)
	host.withoutBaseUrl(options)
	options.NoEmit = core.TSTrue
}

// Only config parsing uses this view. Module resolution and analysis always see the complete job file system.
type plannedConfigHost struct {
	*programHost
	view *configRootView
}

func (host plannedConfigHost) FS() vfs.FS { return host.view }

type configRootView struct {
	vfs.FS
	rootDirectories map[string]bool
	stopped         bool
}

func (view *configRootView) directoryKey(directory string) string {
	return tspath.GetCanonicalFileName(directory, view.UseCaseSensitiveFileNames())
}

// The planner replaces the expanded include list. The parser still needs to know whether it was empty for its
// diagnostics, so let it match an actual prefix of the normal traversal through the first planned root directory.
func (view *configRootView) GetAccessibleEntries(directory string) vfs.Entries {
	if view.stopped {
		return vfs.Entries{}
	}
	entries := view.FS.GetAccessibleEntries(directory)
	if view.rootDirectories[view.directoryKey(directory)] {
		view.stopped = true
		entries.Directories = nil
	}
	return entries
}

func parseProgramConfig(host *programHost, job *protocol.Job) (*tsoptions.ParsedCommandLine, error) {
	var configHost tsoptions.ParseConfigHost = host
	var view *configRootView
	if host.fs.omitInputs && len(job.Roots) > 0 {
		view = &configRootView{FS: host.fs, rootDirectories: make(map[string]bool)}
		for _, root := range job.Roots {
			view.rootDirectories[view.directoryKey(tspath.GetDirectoryPath(root))] = true
		}
		configHost = plannedConfigHost{programHost: host, view: view}
	}
	parsed, unrecoverable := tsoptions.GetParsedCommandLineOfConfigFile(job.Config, &core.CompilerOptions{}, nil, configHost, nil)
	if view != nil && view.stopped && parsed != nil && len(parsed.ParsedConfig.FileNames) == 0 {
		// A batch can start with an excluded file. Only a full traversal can establish that no files match.
		parsed, unrecoverable = tsoptions.GetParsedCommandLineOfConfigFile(job.Config, &core.CompilerOptions{}, nil, host, nil)
	}
	if parsed == nil {
		return nil, fmt.Errorf("Unable to read project: %s (%d errors)", job.Config, len(unrecoverable))
	}
	tsconfig.Tolerate(parsed, job.Config, host.fs, host.currentDirectory)
	parsed.ParsedConfig.FileNames = job.Roots
	parsed.ParsedConfig.ProjectReferences = nil
	host.applyPlannedSettings(job, parsed.ParsedConfig.CompilerOptions)
	return parsed, nil
}

// load parses the job's config natively, replaces its file list with the roots the planner chose (a batch, or the
// roots that exist), and builds and binds the program. The planner calls ts.createProgram with root names and options
// only, so project references are dropped here as well.
func (s *scanRun) load(job *protocol.Job) (*loadedProgram, error) {
	normalizeJob(job)
	currentDirectory := s.scan.CurrentDirectory
	fileSystem := newJobFS(s.fs, job.VirtualScripts)
	host := &programHost{
		currentDirectory:  currentDirectory,
		fs:                fileSystem,
		libPath:           s.libPath,
		parses:            s.parses,
		listed:            s.listed,
		workspacePackages: make(map[string]string, len(job.WorkspacePackages)),
		workspaceEntries:  &workspaceEntries{fs: fileSystem},
	}
	for _, entry := range job.WorkspacePackages {
		host.workspacePackages[entry[0]] = entry[1]
	}

	loaded := &loadedProgram{job: job, fs: fileSystem, host: host}
	configStart := time.Now()
	var commandLine *tsoptions.ParsedCommandLine
	if job.Config != "" {
		parsed, err := parseProgramConfig(host, job)
		if err != nil {
			return nil, err
		}
		commandLine = parsed
	} else {
		commandLine = tsoptions.NewParsedCommandLine(standaloneOptions(job), job.Roots, tspath.ComparePathsOptions{
			UseCaseSensitiveFileNames: s.fs.UseCaseSensitiveFileNames(),
			CurrentDirectory:          currentDirectory,
		})
	}
	// One checker per program. Parallel analysis of a large program runs on forks of it, each with a checker of its
	// own and the rules' caches of its own (program_shards.go), never on a shared checker.
	checkers := 1
	commandLine.ParsedConfig.CompilerOptions.Checkers = &checkers
	loaded.configMs = milliseconds(time.Since(configStart))

	buildStart := time.Now()
	program := compiler.NewProgram(compiler.ProgramOptions{Config: commandLine, Host: host, SingleThreaded: core.TSFalse})
	if program == nil {
		return nil, fmt.Errorf("program %d was not created", job.Index)
	}
	loaded.buildMs = milliseconds(time.Since(buildStart))

	bindStart := time.Now()
	program.BindSourceFiles()
	loaded.bindMs = milliseconds(time.Since(bindStart))

	typeChecker, release := program.GetTypeChecker(context.Background())
	loaded.program = &rule.Program{
		Scan:    s.scan,
		TS:      program,
		Checker: typeChecker,
		Options: program.Options(),
		FS:      fileSystem,
		Index:   job.Index,
	}
	fileSystem.program = loaded.program
	untrack := loaded.program.Track()
	loaded.release = func() {
		untrack()
		release()
	}
	return loaded, nil
}
