package checkrun

// --report-unused-dismissals: scans for dismissal comments that no longer suppress any finding.

import (
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reviewcomment"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const unusedDismissalRuleID = "unused-dismissal"

var (
	dismissalSourceFile      = regexp.MustCompile(`(?i)\.[cm]?[jt]sx?$`)
	dismissalDeclarationFile = regexp.MustCompile(`(?i)\.d\.[cm]?ts$`)
)

type unusedDismissal struct {
	dismissedRule, file, target string
	line                        int
}

func (dismissal unusedDismissal) message() string {
	rule := dismissal.dismissedRule
	if dismissal.target != "" {
		return "This entry no longer dismisses any " + rule + " finding in " + text.TerminalSafe(dismissal.target) +
			". Remove it from .loadwise/dismissed.json."
	}
	return "This `loadwise-reviewed " + rule + "` comment no longer dismisses any " + rule +
		" finding on the next line. Remove it, or move it back above the flagged line."
}

// dismissalReport is what the second scan adds to the check.
type dismissalReport struct {
	unused   []unusedDismissal
	warnings []string
	// stderr is what that scan and the judging print before the report.
	stderr string
}

func (report *dismissalReport) lines() []text.UnusedDismissal {
	lines := make([]text.UnusedDismissal, len(report.unused))
	for index, dismissal := range report.unused {
		lines[index] = text.UnusedDismissal{File: dismissal.file, Line: dismissal.line, RuleID: unusedDismissalRuleID,
			Message: dismissal.message()}
	}
	return lines
}

func (report *dismissalReport) values() []any {
	values := make([]any, len(report.unused))
	for index, dismissal := range report.unused {
		entry := jsv.NewObject()
		entry.Set("ruleId", unusedDismissalRuleID)
		entry.Set("dismissedRule", dismissal.dismissedRule)
		entry.Set("file", dismissal.file)
		entry.Set("line", float64(dismissal.line))
		entry.Set("message", dismissal.message())
		values[index] = entry
	}
	return values
}

// withDismissalCode: a stale dismissal is a finding, so it meets the threshold like any other.
func withDismissalCode(code int, dismissals *dismissalReport) int {
	if code == 0 && dismissals != nil && len(dismissals.unused) > 0 {
		return thresholdMetCode
	}
	return code
}

type reportedSite struct {
	ruleID, file string
	line         float64
}

// scanUnusedDismissals scans again for the findings hidden as contextual and by the baseline, because a comment
// dismisses a finding in either state.
func (c *Context) scanUnusedDismissals() (*dismissalReport, error) {
	check := c.check
	gap, err := c.sourceCoverageGap()
	if err != nil {
		return nil, &abortedCheck{stderr: failureLines(err.Error())}
	}
	if gap != "" {
		return &dismissalReport{stderr: text.TerminalSafe("Unused dismissals were not checked: "+gap+".") + "\n"}, nil
	}
	ownNotes := 0
	// Reuse the first pass's files and syntax trees, but give this pass its
	// own verdicts and notes. A baseline write can invalidate cached files.
	rescan := c.Options
	if check.Baseline.WriteBaseline == nil {
		rescan.reuseSession = c.Session
	}
	second, err := scanCheck(rescan, func(options *lwconfig.CheckOptions) error {
		ownNotes = len(options.Notes)
		options.Format = "json"
		options.Baseline = lwconfig.BaselineOptions{}
		options.Values.IncludeContextual = true
		options.Values.Confidence = false
		options.Values.ReportUnusedDismissals = false
		return nil
	})
	if err != nil {
		return nil, err
	}
	var stderr strings.Builder
	// Check's own notes printed once; the checkers print theirs again.
	writeNotes(&stderr, second.context.Plan.Notes[ownNotes:], second.runs)
	var pillars []string
	var sites []reportedSite
	for index, checker := range checkers(check.Selected) {
		run := second.runs[index]
		if run != nil && run.NotApplicable == "" && run.Code != 0 && run.Code != thresholdMetCode {
			// The report is dropped, and with it the only other word about what the scan left out.
			writeSkippedNotes(&stderr, second.runs)
			stderr.WriteString(failureLines("The " + checker.Title + " scan did not complete (exit code " +
				strconv.Itoa(run.Code) + "). Unused dismissals were not checked."))
			return nil, &abortedCheck{stderr: stderr.String()}
		}
		report, _ := parsedReport(run)
		if report == nil {
			stderr.WriteString("Unused dismissals of " + checker.Title + " rules were not checked: no " + checker.Title +
				" report.\n")
			continue
		}
		pillars = append(pillars, checker.JSONKey)
		root := c.Options.Cwd
		if checker.Name == "maint" {
			root = check.Directory
		}
		findings, _ := report.Array("findings")
		for _, item := range findings {
			finding := item.(*jsv.Object)
			file, isText := finding.String("file")
			line, hasLine := finding.Number("line")
			if isText && hasLine {
				sites = append(sites, reportedSite{finding.Str("ruleId"), c.Env.Path.Resolve(c.Env.Cwd, root, file), line})
			}
		}
	}
	unused, err := second.context.findUnusedDismissals(pillars, sites)
	if err != nil {
		return nil, err
	}
	return &dismissalReport{unused: unused, stderr: stderr.String(), warnings: second.context.Env.Dismissals.Warnings()}, nil
}

// sourceCoverageGap is sourceCoverageGap of check.ts: why a scan of a folder without a source config leaves sources
// unread, so a comment there cannot be judged; "" when it reads them all.
func (c *Context) sourceCoverageGap() (string, error) {
	check := c.check
	if !slices.ContainsFunc(check.Selected, func(name string) bool { return name != "maint" }) ||
		projectConfig(check.Directory) != "" {
		return "", nil
	}
	facts, err := plan.CheckFolder(c.Options.Cwd, check.Directory)
	if err != nil {
		return "", err
	}
	unchecked, skippedSources, err := facts.FixCoverage()
	switch {
	case err != nil:
		return "", err
	case len(unchecked) > 0:
		return "workspace packages are missing a source config: " + strings.Join(unchecked, ", "), nil
	case skippedSources:
		return "no tsconfig.json or jsconfig.json in " + check.Directory + " covers the sources under nested project configs", nil
	}
	return "", nil
}

// dismissalFiles is projectFiles: Git's listing, so ignored folders stay out, or a plain walk outside a checkout.
func (c *Context) dismissalFiles() ([]string, error) {
	directory := c.check.Directory
	defer scanservice.EnableGit()()
	files, listed := system.ListNonLinkFiles(directory)
	if !listed {
		var err error
		if files, err = system.ListFiles(c.Session.FS(), system.NormalizeSlashes(directory), system.InventoryOptions{}); err != nil {
			return nil, err
		}
	}
	for index, file := range files {
		files[index] = c.Env.Path.Resolve(c.Env.Cwd, directory, file)
	}
	return files, nil
}

func (c *Context) findUnusedDismissals(pillars []string, sites []reportedSite) ([]unusedDismissal, error) {
	check := c.check
	sitesByFile := map[string][]reportedSite{}
	for _, site := range sites {
		sitesByFile[site.file] = append(sitesByFile[site.file], site)
	}
	unused := []unusedDismissal{}
	enabled := func(rule, file string) bool {
		pillar := lwconfig.PillarOfRule(rule)
		if pillar == "" && c.isProjectRule(rule) {
			pillar = checkerKeys[maintCommand]
		}
		return pillar != "" && slices.Contains(pillars, pillar) && !slices.Contains(check.Values.Ignore, rule) &&
			check.Settings.MayEnableRule(rule) && check.Settings.IsRuleEnabled(rule, check.Directory, file)
	}
	files, err := c.dismissalFiles()
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		relative := c.Env.RelativePosix(check.Directory, file)
		if strings.HasSuffix("/"+relative, "/.loadwise/dismissed.json") {
			c.Env.Dismissals.LoadDirectory(c.Env.Path.Dirname(c.Env.Path.Dirname(file)))
			continue
		}
		isSource := dismissalSourceFile.MatchString(file) && !dismissalDeclarationFile.MatchString(file)
		if !isSource && !reviewcomment.IsMarkupFile(file) ||
			// Tests are treated differently by many rules, so a comment there cannot be judged from the scan alone.
			sharedmisc.TestPathKindInProject(c.Session.FS(), relative, nil) != "" ||
			check.Settings.IsIgnored(check.Directory, file, false) {
			continue
		}
		contents, readable := c.Env.Sources.Read(file)
		if !readable {
			continue
		}
		c.Env.Dismissals.CheckUnusedSource(file, contents)
		for _, directive := range c.Env.ListReviewDirectives(file, contents) {
			rule := directive.RuleID
			// Per file: an override can turn the rule off for this file while it runs elsewhere.
			if !enabled(rule, file) {
				continue
			}
			used := slices.ContainsFunc(sitesByFile[file], func(site reportedSite) bool {
				return site.ruleID == rule && finish.ReviewCovers(directive, int(site.line))
			})
			if !used {
				unused = append(unused, unusedDismissal{dismissedRule: rule, file: relative, line: directive.Line})
			}
		}
	}
	for _, entry := range c.Env.Dismissals.Unused() {
		if enabled(entry.RuleID, entry.Target) && !check.Settings.IsIgnored(check.Directory, entry.Target, false) {
			unused = append(unused, unusedDismissal{dismissedRule: entry.RuleID, file: c.Env.RelativePosix(check.Directory, entry.File),
				line: entry.Line, target: c.Env.RelativePosix(check.Directory, entry.Target)})
		}
	}
	slices.SortStableFunc(unused, func(left, right unusedDismissal) int {
		if order := jskit.LocaleCompare(left.file, right.file); order != 0 {
			return order
		}
		return left.line - right.line
	})
	return unused, nil
}
