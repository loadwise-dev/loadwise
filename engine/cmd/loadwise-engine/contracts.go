package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/nodeargs"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/contracts"
)

const contractsUsage = `Usage:
  loadwise rel contracts [--changed-since <git-ref>] [--json] [--min-impact <level>] [--ignore <rule-id>] [--workspace <name|path>] [--loadwise-config <file>]

Compares the working tree with the merge base of <git-ref> (default HEAD) and flags changes that break API clients:
  OpenAPI/Swagger JSON or YAML, GraphQL SDL, Protobuf, statically composed tRPC routers, and NestJS controller @Body and return classes.
Removed or required-now inputs behind a version bump (a new /v2 next to a kept /v1) are not flagged.
Reads files and git history only; never uses the network.
Exit codes: 0 no breaking changes, 1 breaking changes found, 2 incomplete comparison or invalid input/configuration.
`

var contractsOptions = []nodeargs.Option{
	{Name: "help", Short: "h", Boolean: true},
	{Name: "changed-since"},
	{Name: "json", Boolean: true},
	{Name: "min-impact"},
	{Name: "loadwise-config"},
	{Name: "ignore"},
	{Name: "workspace"},
	// `check` runs this command in the scanned directory but reports paths from its own working directory.
	{Name: "report-root"},
}

var impactLevels = []string{"low", "medium", "high", "critical"}

func runContracts(args []string) {
	endCommand([]string{"rel", "contracts"}, args, contractsCommand(workingDirectory(), args))
}

// contractsCommand is run of lib/performance/contracts/cli.ts, which prints every failure itself.
func contractsCommand(cwd string, args []string) commandResult {
	var notes []string
	result, err := compareContractsIn(cwd, args, &notes)
	stderr := strings.Join(notes, "")
	if err != nil {
		return commandResult{Stderr: stderr + text.TerminalSafe(err.Error()) + "\n", Code: lwconfig.InvalidInputCode}
	}
	result.Stderr = stderr + result.Stderr
	return result
}

func compareContractsIn(cwd string, args []string, notes *[]string) (commandResult, error) {
	args, err := nodeargs.GlobalOptions(args, os.Getenv)
	if err != nil {
		return commandResult{}, err
	}
	values, err := nodeargs.Parse(args, contractsOptions)
	if err != nil {
		return commandResult{}, err
	}
	if len(values.Positionals) > 0 {
		return commandResult{}, errors.New("contracts takes no paths; run it from the project folder.")
	}
	if values.Bool("help") {
		return commandResult{Stdout: contractsUsage}, nil
	}
	reportRoot, given := values.Last("report-root")
	switch {
	case !given:
		reportRoot = cwd
	case !filepath.IsAbs(reportRoot):
		reportRoot = filepath.Join(cwd, reportRoot)
	}
	var explicit *string
	if config, given := values.Last("loadwise-config"); given {
		explicit = &config
	}
	settings, err := lwconfig.LoadWith(lwconfig.LoadOptions{Directory: cwd, Explicit: explicit, Ignore: values.All("ignore"), Cwd: cwd})
	if err != nil {
		return commandResult{}, err
	}
	for _, note := range settings.Notes {
		*notes = append(*notes, note+"\n")
	}
	minImpact, hasMinImpact := values.Last("min-impact")
	if hasMinImpact && !slices.Contains(impactLevels, minImpact) {
		return commandResult{}, errors.New("--min-impact must be one of " + strings.Join(impactLevels, ", ") + ".")
	}
	includes, err := contractScope(cwd, reportRoot, values.All("workspace"), settings)
	if err != nil {
		return commandResult{}, err
	}
	ref, given := values.Last("changed-since")
	if !given {
		ref = "HEAD"
	}
	compared, err := contracts.Check(cwd, ref, includes)
	if err != nil {
		return commandResult{}, err
	}
	run, err := checkrun.ContractsReport(compared, checkrun.ContractsOptions{
		Directory: cwd, ReportRoot: reportRoot, Ref: ref, Settings: settings,
		JSON: values.Bool("json"), Ignore: values.All("ignore"), MinImpact: minImpact,
	})
	if err != nil {
		return commandResult{}, err
	}
	return commandResult{Stdout: run.Stdout, Stderr: run.Stderr, Code: run.Code}, nil
}

// contractScope is contractScope of cli.ts: which files, named from cwd with forward slashes, are compared.
func contractScope(cwd, reportRoot string, selectors []string, settings *lwconfig.Settings) (func(file string) bool, error) {
	ignored := func(file string) bool { return settings.IsIgnored(cwd, file, false) }
	if len(selectors) == 0 {
		return func(file string) bool { return !ignored(file) }, nil
	}
	folders, err := workspace.SelectedDirectoriesFrom(reportRoot, cwd, selectors)
	if err != nil {
		return nil, err
	}
	return func(file string) bool {
		inSelected := slices.ContainsFunc(folders, func(folder string) bool {
			return folder == "" || folder == "." || strings.HasPrefix(file, folder+"/")
		})
		return inSelected && !ignored(file)
	}, nil
}
