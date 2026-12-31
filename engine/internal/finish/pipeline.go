package finish

import (
	"maps"
	"slices"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

// invalidInputExitCode is scan-outcome invalidInputExitCode: the exit status of a scan that skipped files.
const invalidInputExitCode = 2

// Outcome is what one checker's finish writes and returns.
type Outcome struct {
	Stdout  string
	Stderr  string
	Code    int
	Signals text.Signals
	// Fallback lists the shown findings' rules whose fix builder only JavaScript has, in first-seen order. When it is
	// set nothing was printed: the caller finishes this checker's raw report in JavaScript instead.
	Fallback []string
	// Failure is why --baseline or --write-baseline stopped the report: nothing was printed and Code is 2.
	Failure error
}

// BaselineResult is what applyBaselineOptions did to the shown findings.
type BaselineResult struct {
	// Findings are those the baseline does not account for.
	Findings []*jsv.Object
	// Note is what a --baseline report says beside them.
	Note *text.Baseline
	// Written is set by --write-baseline, which prints Stdout and Stderr in place of a report.
	Written        bool
	Stdout, Stderr string
	Err            error
}

// ApplyBaseline applies --baseline or --write-baseline to a report's shown findings.
type ApplyBaseline func(report *jsv.Object, findings []*jsv.Object) BaselineResult

// apply is the baseline step of printResult: the findings left to report and their note, or false when the report ends
// here with outcome.
func (apply ApplyBaseline) apply(report *jsv.Object, findings []*jsv.Object, outcome *Outcome) ([]*jsv.Object, *text.Baseline, bool) {
	if apply == nil {
		return findings, nil, true
	}
	result := apply(report, findings)
	switch {
	case result.Err != nil:
		outcome.Failure, outcome.Code = result.Err, invalidInputExitCode
		return nil, nil, false
	case result.Written:
		outcome.Stdout, outcome.Stderr = result.Stdout, result.Stderr
		if hasSkippedFiles(report) {
			outcome.Code = invalidInputExitCode
		}
		return nil, nil, false
	}
	SetFindings(report, result.Findings)
	report.Set("baselineHidden", float64(result.Note.Hidden))
	if result.Note.Stale == nil {
		report.Set("baselineStale", nil)
	} else {
		report.Set("baselineStale", float64(*result.Note.Stale))
	}
	return result.Findings, result.Note, true
}

// SourceRun is one performance, reliability, accessibility or security report to finish: the printResult inputs.
type SourceRun struct {
	// Pillar is "performance", "reliability", "accessibility" or "security".
	Pillar string
	// Result is the checker's ScanResult; its findings have no ids yet.
	Result *jsv.Object
	// Project is values.project; HasProject is false for undefined.
	Project    string
	HasProject bool
	// Settings is values.settings; nil for none.
	Settings *Settings
	Skipped  SkippedRules
	// Ignore is values.ignore; IncludeContextual values['include-contextual'] (nil for undefined); MinImpact
	// values['min-impact'] ("" for undefined); FailOn values['fail-on'].
	Ignore            []string
	IncludeContextual *bool
	MinImpact         string
	FailOn            string
	// FilterFindings, when set, filters shown findings for changed-lines mode after selection/sorting and before baselines.
	FilterFindings func([]*jsv.Object) []*jsv.Object
	// ChangedLines selects the terse changed-lines output format.
	ChangedLines bool
	// Baseline is set under --baseline and --write-baseline.
	Baseline ApplyBaseline
	// AttachFixes is attachSiteFixes over the shown findings; it returns what the builders wrote to stderr.
	AttachFixes func(findings []*jsv.Object) string
	// Replace, when set, finishes the report in place of printResult: the scan --fix takes its edits from.
	Replace func(run SourceRun) Outcome
	// NeedsJavaScriptFix reports a rule whose fix builder is not ported; nil when every builder is.
	NeedsJavaScriptFix func(ruleID string) bool
	// Output is how the report prints; its Baseline, ChangedLines and Incomplete are set here.
	Output text.SourceOptions
}

// watchImpactByRule is the performance printResult table: the editor watcher prints performance, reliability and
// accessibility findings in one report, so all three tables apply, later ones winning.
var watchImpactByRule = sync.OnceValue(func() map[string]string {
	table := map[string]string{}
	for _, pillar := range []string{"performance", "reliability", "accessibility"} {
		maps.Copy(table, rules().Pillars[pillar].ImpactByRule)
	}
	return table
})

func pillarContracts(pillars ...string) func(*jsv.Object) bool {
	return func(finding *jsv.Object) bool {
		ruleID := JSString(finding.Get("ruleId"))
		for _, pillar := range pillars {
			if slices.Contains(rules().Pillars[pillar].ContractRules, ruleID) {
				return true
			}
		}
		return false
	}
}

func (e *Env) findingRoot(run SourceRun) string {
	project := "."
	if run.HasProject {
		project = run.Project
	}
	return e.FindProjectRoot(e.Resolve(project))
}

func hasSkippedFiles(report *jsv.Object) bool {
	skipped, _ := report.Get("skippedFiles").([]any)
	return len(skipped) > 0
}

func (r SourceRun) selectOptions() SelectOptions {
	return SelectOptions{
		Filtered:          r.ChangedLines || r.FilterFindings != nil || r.Baseline != nil,
		Pillar:            r.Pillar,
		Settings:          r.Settings,
		Ignore:            r.Ignore,
		IncludeContextual: r.IncludeContextual,
		MinImpact:         r.MinImpact,
	}
}

// attachFixesAndExamples is the shared end of both printResult functions before printing: the site fixes of the shown
// findings, then `fixable` and the generic example of each. When a shown finding needs a builder only JavaScript has,
// it records the rules in outcome.Fallback, attaches nothing and returns false.
func (e *Env) attachFixesAndExamples(run SourceRun, findings []*jsv.Object, outcome *Outcome) bool {
	if outcome.Fallback = UnportedFixRules(findings, run.NeedsJavaScriptFix); len(outcome.Fallback) > 0 {
		return false
	}
	if len(findings) > 0 && run.AttachFixes != nil {
		outcome.Stderr += run.AttachFixes(findings)
	}
	for _, finding := range findings {
		finding.Set("fixable", jsv.Truthy(finding.Get("fix")))
		e.AttachExample(finding)
	}
	return true
}

// FinishSourcePillar is performance/cli/cli-output printResult for the performance, reliability and accessibility
// checkers.
func (e *Env) FinishSourcePillar(run SourceRun) Outcome {
	if run.Replace != nil {
		return run.Replace(run)
	}
	result := run.Result
	e.AssignSourceIDs(Findings(result), e.findingRoot(run))
	findings := e.SelectSourceFindings(result, run.Skipped, run.selectOptions())
	findings = SortByImpactWithinFiles(FilterMinImpact(AnnotateImpact(findings, watchImpactByRule()), run.MinImpact))
	if run.FilterFindings != nil {
		findings = run.FilterFindings(findings)
	}
	SetFindings(result, findings)
	var outcome Outcome
	findings, baseline, reported := run.Baseline.apply(result, findings, &outcome)
	if !reported {
		return outcome
	}
	contractOnly := run.FailOn == "contract"
	isContract := pillarContracts("performance", "reliability")
	if contractOnly {
		result.Set("contractFindingCount", float64(countWhere(findings, isContract)))
	}
	if !e.attachFixesAndExamples(run, findings, &outcome) {
		return outcome
	}
	output := run.Output
	output.Baseline, output.ChangedLines = baseline, run.ChangedLines
	output.ReviewPlace = e.reviewPlace(e.Cwd)
	outcome.Stdout, outcome.Signals = text.SourcePillarOutput(result, output)
	switch {
	case hasSkippedFiles(result):
		outcome.Code = invalidInputExitCode
	case exitCount(run.Settings, findings, contractOnly, isContract, result) > 0:
		outcome.Code = 1
	}
	return outcome
}

// FinishSecurity is shared/reporting/source-report printResult for the security checker.
func (e *Env) FinishSecurity(run SourceRun) Outcome {
	if run.Replace != nil {
		return run.Replace(run)
	}
	result := run.Result
	e.AssignSourceIDs(Findings(result), e.findingRoot(run))
	findings := e.SelectSecurityFindings(result, run.Skipped, run.selectOptions())
	if run.FilterFindings != nil {
		findings = run.FilterFindings(findings)
		SetFindings(result, findings)
	}
	incomplete := IncompleteDependencyCoverage(result, false)
	var outcome Outcome
	findings, baseline, reported := run.Baseline.apply(result, findings, &outcome)
	if !reported {
		if outcome.Failure == nil {
			outcome.Code = 0
		}
		return outcome
	}
	contractOnly := run.FailOn == "contract"
	isContract := pillarContracts("security")
	if contractOnly {
		result.Set("contractFindingCount", float64(countWhere(findings, isContract)))
	}
	if !e.attachFixesAndExamples(run, findings, &outcome) {
		return outcome
	}
	output := run.Output
	output.Baseline, output.ChangedLines, output.Incomplete = baseline, run.ChangedLines, incomplete
	output.ReviewPlace = e.reviewPlace(e.Cwd)
	outcome.Stdout, outcome.Signals = text.SecurityOutput(result, output)
	switch {
	case incomplete != "":
		outcome.Code = invalidInputExitCode
	case exitCount(run.Settings, findings, contractOnly, isContract, result) > 0:
		outcome.Code = 1
	}
	return outcome
}

// exitCount is `values.settings?.exitCount(...) ?? fallback`: without settings, the contract count under
// --fail-on contract, else the findings that are not contextual.
func exitCount(settings *Settings, findings []*jsv.Object, contractOnly bool, isContract func(*jsv.Object) bool, result *jsv.Object) int {
	if settings != nil {
		if contractOnly {
			return settings.ExitCount(findings, isContract, nil)
		}
		return settings.ExitCount(findings, nil, nil)
	}
	if contractOnly {
		count, _ := result.Get("contractFindingCount").(float64)
		return int(count)
	}
	return countWhere(findings, func(finding *jsv.Object) bool { return !jsv.Truthy(finding.Get("contextualReason")) })
}

// IncompleteDependencyCoverage is security/deps/scan incompleteDependencyCoverage: why the dependency scan does not
// cover the lockfile, "" when it does. requireEveryIdentity also reports a partly checked lockfile.
func IncompleteDependencyCoverage(result *jsv.Object, requireEveryIdentity bool) string {
	coverage, _ := result.Get("dependencyCoverage").(*jsv.Object)
	if coverage == nil {
		return ""
	}
	skipped := coverage.Get("skippedIdentities")
	if skipped == float64(0) {
		return ""
	}
	lockfile := JSString(coverage.Get("lockfile"))
	if result.Get("scannedPackages") == float64(0) {
		return "none of the package identities in " + lockfile + " could be checked"
	}
	if requireEveryIdentity {
		noun := "identities"
		if skipped == float64(1) {
			noun = "identity"
		}
		return "the dependency scan skipped " + JSString(skipped) + " " + noun + " in " + lockfile
	}
	return ""
}

// MaintRun is one maintainability report to finish: scanProject from the sort on, filterAdvisories, processBaseline,
// the site fixes and printScanReport. --fix stays in JavaScript.
type MaintRun struct {
	// Report is the scan's report; Root the scanned project folder.
	Report   *jsv.Object
	Root     string
	Settings *Settings
	// MinImpact is values['min-impact'] ("" for undefined).
	MinImpact         string
	IncludeContextual bool
	// FailOnAll is --fail-on all; the default is contract.
	FailOnAll bool
	// FilterFindings, when set, filters shown findings for changed-lines mode after settings.Apply.
	FilterFindings func([]*jsv.Object) []*jsv.Object
	// ChangedLines selects the terse changed-lines output format.
	ChangedLines bool
	// Baseline is set under --baseline and --write-baseline.
	Baseline ApplyBaseline
	// PrepareFixes, when set, starts building the fixes of these findings, before it is settled which of them AttachFixes
	// gets. It must not keep the findings. A report that a filter or a baseline may leave with
	// few findings goes without.
	PrepareFixes func(findings []*jsv.Object)
	// AttachFixes is prepareScanFixes for a source scan.
	AttachFixes func(findings []*jsv.Object)
	Output      text.MaintOptions
}

// reportable are the findings that may still be reported when they reach the report as they are now.
func (run MaintRun) reportable(findings []*jsv.Object) []*jsv.Object {
	off, shown := map[string]bool{}, map[string]bool{}
	if run.Settings != nil {
		for _, finding := range findings {
			ruleID := finding.Str("ruleId")
			if _, known := off[ruleID]; !known {
				off[ruleID], shown[ruleID] = run.Settings.IsRuleOffEverywhere(ruleID), run.Settings.MayShowHiddenRule(ruleID)
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(findings), func(finding *jsv.Object) bool {
		ruleID := finding.Str("ruleId")
		if off[ruleID] {
			return true
		}
		hidden := jsv.Truthy(finding.Get("contextualReason")) ||
			run.Settings != nil && !shown[ruleID] && DefaultHidingReason(finding) != ""
		return hidden && !run.IncludeContextual && !isMaintContract(finding)
	})
}

// FinishMaint is the maintainability CLI from the scan's report to its exit status.
func (e *Env) FinishMaint(run MaintRun) Outcome {
	report := run.Report
	findings := Findings(report)
	if run.PrepareFixes != nil && report.Get("mode") == "source" && run.FilterFindings == nil && run.Baseline == nil {
		run.PrepareFixes(run.reportable(findings))
	}
	SortMaintFindings(findings)
	if report.Get("mode") == "source" {
		e.AssignMaintIDs(findings, run.Root, e.ApplyReviewDirectives(findings, run.Root))
	} else {
		e.AssignMaintIDs(findings, run.Root, nil)
	}
	e.Dismissals.Apply(findings, run.Root)
	if run.Settings != nil {
		findings = run.Settings.Apply(findings, run.Root)
	}
	if run.FilterFindings != nil {
		findings = run.FilterFindings(findings)
	}
	SetFindings(report, findings)
	FilterMaintAdvisories(report, run.MinImpact, run.IncludeContextual)
	var outcome Outcome
	_, baseline, reported := run.Baseline.apply(report, Findings(report), &outcome)
	if !reported {
		return outcome
	}
	CountMaintContracts(report)
	if report.Get("mode") == "source" {
		if run.AttachFixes != nil {
			run.AttachFixes(Findings(report))
		}
	}
	output := run.Output
	output.Baseline, output.ChangedLines = baseline, run.ChangedLines
	output.ReviewPlace = e.reviewPlace(run.Root)
	outcome.Stdout, outcome.Signals = text.MaintOutput(report, output)
	switch {
	case hasSkippedFiles(report):
		outcome.Code = invalidInputExitCode
	case run.Settings != nil:
		outcome.Code = MaintExitCode(report, run.Settings, run.FailOnAll)
	}
	return outcome
}
