package checkrun

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

// `loadwise fix` reads one internal form of check: `check --runs --json --fix-selection all|<id,id>` prints what
// scanForFixes of lib/shared/check.ts takes from its checker children and asks about the folder:
//
//	{"runs": [{"checker": "maint", "code": 1, "stdout": "<the child's report>", "stderr": "", "notApplicable": ""}],
//	 "notes": ["<a line check prints beyond those of parsing the command line>"],
//	 "facts": {"projectConfig": "<tsconfig.json or jsconfig.json, or \"\">", "uncheckedWorkspaces": ["<name>"],
//	   "skippedSources": false, "readOnlyProjects": false}}
//
// Runs are in report order. A checker skipped for lack of a source configuration has no run, and notApplicable is
// left out of the others. The status is 0 whatever the checkers found.
type runsReport struct {
	Runs  []checkerRun `json:"runs"`
	Notes []string     `json:"notes"`
	Facts fixScanFacts `json:"facts"`
}

type checkerRun struct {
	Checker       string `json:"checker"`
	Code          int    `json:"code"`
	Stdout        string `json:"stdout"`
	Stderr        string `json:"stderr"`
	NotApplicable string `json:"notApplicable,omitempty"`
}

type fixScanFacts struct {
	ProjectConfig       string   `json:"projectConfig"`
	UncheckedWorkspaces []string `json:"uncheckedWorkspaces"`
	SkippedSources      bool     `json:"skippedSources"`
	ReadOnlyProjects    bool     `json:"readOnlyProjects"`
}

// internalFlags are the check arguments only Loadwise itself passes; help does not list them.
type internalFlags struct {
	fixSelection *string
	runs         bool
}

// takeInternalFlags removes the internal flags from the command line before it is parsed as check's.
func takeInternalFlags(argv []string) ([]string, internalFlags, error) {
	var flags internalFlags
	var kept []string
	for index := 0; index < len(argv); index++ {
		argument := argv[index]
		value, attached := strings.CutPrefix(argument, "--fix-selection=")
		switch {
		case argument == "--":
			return append(kept, argv[index:]...), flags, nil
		case argument == "--runs":
			flags.runs = true
		case attached:
			flags.fixSelection = &value
		case argument == "--fix-selection":
			if index+1 == len(argv) {
				return nil, flags, &plan.Error{Message: "Option '--fix-selection <value>' argument missing", ExitCode: invalidInputCode}
			}
			index++
			flags.fixSelection = &argv[index]
		default:
			kept = append(kept, argument)
		}
	}
	return kept, flags, nil
}

func (flags internalFlags) apply(check *lwconfig.CheckOptions) error {
	if check.Format != "json" {
		if flags.fixSelection != nil {
			return &plan.Error{Message: "--fix-selection is only valid with --json and without --fix.", ExitCode: invalidInputCode}
		}
		if flags.runs {
			return &plan.Error{Message: "--runs is only valid with --json.", ExitCode: invalidInputCode}
		}
	}
	check.FixSelection, check.Runs = flags.fixSelection, flags.runs
	return nil
}

// runsResult is the output of `check --runs` for the finished checkers.
func (c *Context) runsResult(runs []*text.ChildRun) (*Result, error) {
	facts, err := c.fixScanFacts()
	if err != nil {
		return nil, err
	}
	report := runsReport{Runs: []checkerRun{}, Facts: facts,
		Notes: append([]string{}, c.Plan.Notes[len(c.check.Notes):]...)}
	for index, run := range dedupeMissingBaseNotes(runs) {
		if run != nil {
			report.Runs = append(report.Runs, checkerRun{Checker: c.check.Selected[index], Code: run.Code, Stdout: run.Stdout,
				Stderr: run.Stderr, NotApplicable: run.NotApplicable})
		}
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(report); err != nil {
		return nil, err
	}
	return &Result{Stdout: out.String()}, nil
}

func (c *Context) selectsSourceChecker() bool {
	return slices.ContainsFunc(c.check.Selected, func(name string) bool { return name != "maint" })
}

// fixScanFacts answers usesReadOnlyProjects and requireFixCoverage of check.ts for the checked folder.
func (c *Context) fixScanFacts() (fixScanFacts, error) {
	directory := c.check.Directory
	facts := fixScanFacts{ProjectConfig: projectConfig(directory), UncheckedWorkspaces: []string{}}
	readOnly, err := c.usesReadOnlyProjects()
	if err != nil {
		return facts, err
	}
	facts.ReadOnlyProjects = readOnly
	if !c.selectsSourceChecker() || facts.ProjectConfig != "" {
		return facts, nil
	}
	folder, err := c.checkFolder(directory)
	if err != nil {
		return facts, err
	}
	unchecked, skipped, err := folder.FixCoverage()
	if err != nil {
		return facts, unsupported("a folder whose file listing failed (%s)", err.Error())
	}
	facts.UncheckedWorkspaces, facts.SkippedSources = append(facts.UncheckedWorkspaces, unchecked...), skipped
	return facts, nil
}
