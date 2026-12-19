package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"time"

	"github.com/microsoft/typescript-go/internal/compiler"
	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/internal/tsoptions"
	"github.com/microsoft/typescript-go/internal/tspath"
	"github.com/microsoft/typescript-go/loadwise/internal/protocol"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

var (
	sourceInputPattern = regexp.MustCompile(`(?i)\.[cm]?[jt]sx?$`)
	declarationPattern = regexp.MustCompile(`(?i)\.d\.[cm]?ts$`)
)

// isSourceInput mirrors lib/performance/analysis/source-inputs.ts.
func isSourceInput(fileName string) bool {
	return sourceInputPattern.MatchString(fileName) && !declarationPattern.MatchString(fileName)
}

// loadedProgram is one planned program, parsed and bound, with the checker its analysis uses.
type loadedProgram struct {
	job      *protocol.Job
	program  *rule.Program
	fs       *jobFS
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

// standaloneOptions are the settings of the planner's config-less sweep (standaloneOptions in
// lib/performance/projects.ts).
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
func applyPlannedSettings(job *protocol.Job, options *core.CompilerOptions) {
	if jsx, ok := plannedNumber(job, "jsx"); ok && options.Jsx == core.JsxEmitNone {
		options.Jsx = core.JsxEmit(jsx)
	}
	withoutEmitOptions(options)
	withoutBaseUrl(options)
	options.NoEmit = core.TSTrue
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
		workspacePackages: make(map[string]string, len(job.WorkspacePackages)),
		workspaceEntries:  &workspaceEntries{fs: fileSystem},
	}
	for _, entry := range job.WorkspacePackages {
		host.workspacePackages[entry[0]] = entry[1]
	}

	loaded := &loadedProgram{job: job, fs: fileSystem}
	configStart := time.Now()
	var commandLine *tsoptions.ParsedCommandLine
	if job.Config != "" {
		parsed, unrecoverable := tsoptions.GetParsedCommandLineOfConfigFile(job.Config, &core.CompilerOptions{}, nil, host, nil)
		if parsed == nil {
			return nil, fmt.Errorf("Unable to read project: %s (%d errors)", job.Config, len(unrecoverable))
		}
		commandLine = parsed
		commandLine.ParsedConfig.FileNames = job.Roots
		commandLine.ParsedConfig.ProjectReferences = nil
		applyPlannedSettings(job, commandLine.ParsedConfig.CompilerOptions)
	} else {
		commandLine = tsoptions.NewParsedCommandLine(standaloneOptions(job), job.Roots, tspath.ComparePathsOptions{
			UseCaseSensitiveFileNames: s.fs.UseCaseSensitiveFileNames(),
			CurrentDirectory:          currentDirectory,
		})
	}
	// One checker per program: the analysis of a program is serial, like the TypeScript engine's, so that caches and
	// order-dependent analyses (function summaries, taint) see the files in the same order.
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
