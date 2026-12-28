package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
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

var contractsOptions = []lwconfig.Option{
	{Name: "help", Type: "boolean", Short: "h"},
	{Name: "changed-since", Type: "string"},
	{Name: "json", Type: "boolean"},
	{Name: "min-impact", Type: "string"},
	{Name: "loadwise-config", Type: "string"},
	{Name: "ignore", Type: "string", Multiple: true},
	{Name: "workspace", Type: "string", Multiple: true},
	// `check` runs this command in the scanned directory but reports paths from its own working directory.
	{Name: "report-root", Type: "string"},
}

var impactLevels = []string{"low", "medium", "high", "critical"}

func runContracts(args []string) {
	runWhole([]string{"rel", "contracts"}, args, func() commandResult { return contractsCommand(workingDirectory(), args) })
}

// contractsCommand prints every failure itself.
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
	typed := args
	args, err := lwconfig.Preprocess(args, os.Getenv)
	if err != nil {
		return commandResult{}, err
	}
	values, err := lwconfig.ParseArgs(args, contractsOptions)
	if err != nil {
		// Preprocess has replaced this option by its older name.
		if slices.Contains(typed, "--all-findings") {
			err = lwconfig.RenameUnknownOption(err, "--include-contextual", "--all-findings")
		}
		return commandResult{}, lwconfig.NameUnknownOption(err, "rel contracts", contractsUsage)
	}
	if len(values.Positionals) > 0 {
		return commandResult{}, errors.New("contracts takes no paths; run it from the project folder.")
	}
	if values.Booleans["help"] {
		return commandResult{Stdout: contractsUsage}, nil
	}
	reportRoot, given := values.Strings["report-root"]
	switch {
	case !given:
		reportRoot = cwd
	case !filepath.IsAbs(reportRoot):
		reportRoot = filepath.Join(cwd, reportRoot)
	}
	var explicit *string
	if config, given := values.Strings["loadwise-config"]; given {
		explicit = &config
	}
	settings, err := lwconfig.LoadWith(lwconfig.LoadOptions{Directory: cwd, Explicit: explicit, Ignore: values.Multiples["ignore"], Cwd: cwd})
	if err != nil {
		return commandResult{}, err
	}
	for _, note := range settings.Notes {
		*notes = append(*notes, note+"\n")
	}
	minImpact, hasMinImpact := values.Strings["min-impact"]
	if hasMinImpact && !slices.Contains(impactLevels, minImpact) {
		return commandResult{}, errors.New("--min-impact must be one of " + strings.Join(impactLevels, ", ") + ".")
	}
	includes, err := plan.ContractScope(reportRoot, cwd, values.Multiples["workspace"], func(file string) bool {
		return settings.IsIgnored(cwd, file, false)
	})
	if err != nil {
		return commandResult{}, err
	}
	ref, given := values.Strings["changed-since"]
	if !given {
		ref = "HEAD"
	}
	compared, err := contracts.Check(cwd, ref, includes)
	if err != nil {
		return commandResult{}, err
	}
	run, err := checkrun.ContractsReport(compared, checkrun.ContractsOptions{
		Directory: cwd, ReportRoot: reportRoot, Ref: ref, Settings: settings,
		JSON: values.Booleans["json"], Ignore: values.Multiples["ignore"], MinImpact: minImpact,
	})
	if err != nil {
		return commandResult{}, err
	}
	return commandResult{Stdout: run.Stdout, Stderr: run.Stderr, Code: run.Code}, nil
}
