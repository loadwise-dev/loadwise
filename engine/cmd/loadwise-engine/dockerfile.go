package main

import (
	"errors"
	"os"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/formats"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/nodeargs"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/secfiles"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

const dockerfileUsage = `Usage:
  loadwise sec dockerfile <paths...> [--format text|json|sarif|github] [--json] [--min-impact low|medium|high|critical] [--all-findings] [--loadwise-config <file>]

Checks only the named Dockerfiles.
Exit codes: 0 passed, 1 findings, 2 invalid input or configuration.
`

var dockerfileOptions = []nodeargs.Option{
	{Name: "help", Short: "h", Boolean: true},
	{Name: "json", Boolean: true},
	{Name: "format"},
	{Name: "min-impact"},
	{Name: "include-contextual", Boolean: true},
	{Name: "loadwise-config"},
}

// The long options the usage text mentions, in its order, which an unknown option is compared with.
var dockerfileOptionNames = []string{"format", "json", "min-impact", "all-findings", "loadwise-config"}

func runDockerfile(args []string) {
	result := dockerfileCommand(workingDirectory(), args)
	// The Node CLI reports an unexpected failure to Sentry when asked to, which this binary cannot.
	if result.Threw && reportsCrashes(os.Getenv) && strings.Contains(result.Stderr, unexpectedErrorPrefix) {
		os.Exit(unplannedExitCode)
	}
	endCommand([]string{"sec", "dockerfile"}, args, result)
}

const unexpectedErrorPrefix = "Unexpected Loadwise error."

func reportsCrashes(getenv func(string) string) bool {
	enabled := getenv("LOADWISE_CRASH_REPORTS")
	return enabled == "1" || enabled == "true" || getenv("LOADWISE_SENTRY_DSN") != ""
}

// dockerfileCommand is runSpecializedFiles('dockerfile') of lib/security/cli.ts.
func dockerfileCommand(cwd string, args []string) commandResult {
	args, err := nodeargs.GlobalOptions(args, os.Getenv)
	if err != nil {
		return commandResult{Stderr: err.Error() + "\n", Code: lwconfig.InvalidInputCode, Threw: true}
	}
	var notes []string
	result, err := checkDockerfiles(cwd, args, &notes)
	if err != nil {
		result = dockerfileFailure(err)
	}
	result.Stderr = strings.Join(notes, "") + result.Stderr
	return result
}

// dockerfileFailure words a thrown error as dispatch and bin/loadwise.ts print it.
func dockerfileFailure(err error) commandResult {
	failure := &lwconfig.Error{Message: err.Error()}
	if parseError, isParseError := errors.AsType[*nodeargs.Error](err); isParseError {
		if parseError.UnknownLong != "" {
			failure.Message = unknownDockerfileOption(parseError.UnknownLong)
		} else {
			failure.Usage = true
		}
	} else if configError, isConfigError := errors.AsType[*lwconfig.Error](err); isConfigError {
		failure = configError
	}
	return commandResult{Stderr: failure.Stderr(), Code: lwconfig.InvalidInputCode, Threw: true}
}

func unknownDockerfileOption(typed string) string {
	suggestion := ""
	if name, found := system.NearestMatch(typed, dockerfileOptionNames); found {
		suggestion = " Did you mean --" + name + "?"
	}
	return "Unknown option --" + typed + "." + suggestion + " Run loadwise sec dockerfile --help for the options."
}

func checkDockerfiles(cwd string, args []string, notes *[]string) (commandResult, error) {
	values, err := nodeargs.Parse(args, dockerfileOptions)
	if err != nil {
		return commandResult{}, err
	}
	if values.Bool("help") {
		return commandResult{Stdout: dockerfileUsage}, nil
	}
	format, hasFormat := values.Last("format")
	if hasFormat && format == "" {
		return commandResult{}, errors.New("--format must be text, json, sarif, github.")
	}
	format, err = formats.ResolveFormat(format, values.Bool("json"), false)
	if err != nil {
		return commandResult{}, err
	}
	minImpact, hasMinImpact := values.Last("min-impact")
	if hasMinImpact && !slices.Contains(impactLevels, minImpact) {
		return commandResult{}, errors.New("--min-impact must be one of " + strings.Join(impactLevels, ", ") + ".")
	}
	if len(values.Positionals) == 0 {
		return commandResult{}, errors.New("Pass at least one Dockerfile.")
	}
	var explicit *string
	if config, given := values.Last("loadwise-config"); given {
		explicit = &config
	}
	settings, err := lwconfig.LoadWith(lwconfig.LoadOptions{Directory: cwd, Explicit: explicit, Cwd: cwd})
	if err != nil {
		return commandResult{}, err
	}
	for _, note := range settings.Notes {
		*notes = append(*notes, note+"\n")
	}
	scan, err := secfiles.ScanDockerfiles(secfiles.Options{
		FS:               osvfs.FS(),
		CurrentDirectory: tspath.NormalizeSlashes(cwd),
		IsIgnored:        func(file string, subtree bool) bool { return settings.IsIgnored(cwd, file, subtree) },
	}, values.Positionals)
	if err != nil {
		return commandResult{}, err
	}
	for _, line := range scan.Stderr {
		*notes = append(*notes, line+"\n")
	}
	return reportDockerfiles(cwd, scan, settings, dockerfileReport{
		format: format, minImpact: minImpact, includeContextual: values.Bool("include-contextual"),
	})
}

type dockerfileReport struct {
	format            string
	minImpact         string
	includeContextual bool
}

// reportDockerfiles is report.printResult over the scan, with a skipped file making the exit code 2.
func reportDockerfiles(cwd string, scan secfiles.Result, settings *lwconfig.Settings, options dockerfileReport) (commandResult, error) {
	result := jsv.NewObject()
	result.Set("scannedFiles", float64(scan.ScannedFiles))
	findings := []any{}
	for _, found := range scan.Findings {
		finding, err := finish.FromRule(found)
		if err != nil {
			return commandResult{}, err
		}
		findings = append(findings, finding)
	}
	result.Set("findings", findings)
	if len(scan.SkippedFiles) > 0 {
		skipped := make([]any, len(scan.SkippedFiles))
		for index, file := range scan.SkippedFiles {
			skipped[index] = jsv.NewObject(jsv.Member{Key: "file", Value: file.File}, jsv.Member{Key: "reason", Value: file.Reason})
		}
		result.Set("skippedFiles", skipped)
	}
	env := checkrun.StandaloneEnv(cwd)
	registry := source.BuildersWith(env.SourceBuilderOptions())
	loader := env.Loader()
	outcome := env.FinishSecurity(finish.SourceRun{
		Pillar:            "security",
		Result:            result,
		Settings:          finish.NewSettings(env, checkrun.StandaloneSettings(settings)),
		Skipped:           finish.SelectSkippedRules(false, settings.MayShowHiddenRule),
		IncludeContextual: &options.includeContextual,
		MinImpact:         options.minImpact,
		AttachFixes: func(findings []*jsv.Object) string {
			return sitefix.AttachSource(findings, loader, registry, sitefix.Options{})
		},
		Output: text.SourceOptions{
			Format:              options.format,
			IncludeContextual:   options.includeContextual,
			Pillar:              "security",
			Root:                cwd,
			RepositoryDirectory: cwd,
			Render:              checkrun.Renderer(cwd),
		},
	})
	code := outcome.Code
	if len(scan.SkippedFiles) > 0 {
		code = lwconfig.InvalidInputCode
	}
	return commandResult{Stdout: outcome.Stdout, Stderr: outcome.Stderr, Code: code}, nil
}
