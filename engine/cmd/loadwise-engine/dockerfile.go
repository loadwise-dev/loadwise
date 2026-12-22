package main

import (
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/formats"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/secfiles"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const dockerfileUsage = `Usage:
  loadwise sec dockerfile <paths...> [--format text|json|sarif|github] [--json] [--min-impact low|medium|high|critical] [--all-findings] [--loadwise-config <file>]

Checks only the named Dockerfiles.
Exit codes: 0 passed, 1 findings, 2 invalid input or configuration.
`

var dockerfileOptions = []lwconfig.Option{
	{Name: "help", Type: "boolean", Short: "h"},
	{Name: "json", Type: "boolean"},
	{Name: "format", Type: "string"},
	{Name: "min-impact", Type: "string"},
	{Name: "include-contextual", Type: "boolean"},
	{Name: "loadwise-config", Type: "string"},
}

var unknownLongOption = regexp.MustCompile(`^Unknown option '--([^'=]+)`)

// The long options the usage text mentions, in its order, which an unknown option is compared with.
var dockerfileOptionNames = []string{"format", "json", "min-impact", "all-findings", "loadwise-config"}

func runDockerfile(args []string) {
	runWhole([]string{"sec", "dockerfile"}, args, func() commandResult {
		result := dockerfileCommand(workingDirectory(), args)
		// A run that opted in to crash reports has the launcher send one, in place of the hint about asking.
		if result.Threw && checkrun.ReportsCrashes(args, os.Getenv) {
			if stderr, hinted := strings.CutSuffix(result.Stderr, checkrun.UnexpectedErrorNote+"\n"); hinted {
				result.Stderr = stderr
				checkrun.LauncherRequest{CrashReport: true}.Send(os.Getenv)
			}
		}
		return result
	})
}

// dockerfileCommand is runSpecializedFiles('dockerfile') of lib/security/cli.ts.
func dockerfileCommand(cwd string, args []string) commandResult {
	args, err := lwconfig.Preprocess(args, os.Getenv)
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
	if configError, isConfigError := errors.AsType[*lwconfig.Error](err); isConfigError {
		failure = configError
	}
	if match := unknownLongOption.FindStringSubmatch(failure.Message); match != nil {
		failure = &lwconfig.Error{Message: unknownDockerfileOption(match[1])}
	} else if strings.HasPrefix(failure.Message, "Unknown option '") {
		// An unknown short option is a usage error, with no hint about crash reports.
		failure = &lwconfig.Error{Message: failure.Message, Usage: true}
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
	values, err := lwconfig.ParseArgs(args, dockerfileOptions)
	if err != nil {
		return commandResult{}, err
	}
	if values.Booleans["help"] {
		return commandResult{Stdout: dockerfileUsage}, nil
	}
	format, hasFormat := values.Strings["format"]
	if hasFormat && format == "" {
		return commandResult{}, errors.New("--format must be text, json, sarif, github.")
	}
	format, err = formats.ResolveFormat(format, values.Booleans["json"], false)
	if err != nil {
		return commandResult{}, err
	}
	minImpact, hasMinImpact := values.Strings["min-impact"]
	if hasMinImpact && !slices.Contains(impactLevels, minImpact) {
		return commandResult{}, errors.New("--min-impact must be one of " + strings.Join(impactLevels, ", ") + ".")
	}
	if len(values.Positionals) == 0 {
		return commandResult{}, errors.New("Pass at least one Dockerfile.")
	}
	var explicit *string
	if config, given := values.Strings["loadwise-config"]; given {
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
		FS:               observed.FS(),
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
		format: format, minImpact: minImpact, includeContextual: values.Booleans["include-contextual"],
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
