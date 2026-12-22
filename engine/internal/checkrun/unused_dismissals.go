package checkrun

// --report-unused-dismissals: scanUnusedDismissals of lib/shared/check.ts and findUnusedDismissals of
// lib/shared/reporting/unused-dismissals.ts.

import (
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const unusedDismissalRuleID = "unused-dismissal"

var (
	dismissalSourceFile      = regexp.MustCompile(`(?i)\.[cm]?[jt]sx?$`)
	dismissalDeclarationFile = regexp.MustCompile(`(?i)\.d\.[cm]?ts$`)
)

type unusedDismissal struct {
	dismissedRule, file string
	line                int
}

func (dismissal unusedDismissal) message() string {
	rule := dismissal.dismissedRule
	return "This `loadwise-reviewed " + rule + "` comment no longer dismisses a " + rule +
		" finding on the next line. Remove it, or move it back above the flagged line."
}

// dismissalReport is what the second scan adds to the check.
type dismissalReport struct {
	unused []unusedDismissal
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
	sources := slices.ContainsFunc(check.Selected, func(name string) bool { return name != "maint" })
	if sources && projectConfig(check.Directory) == "" {
		return nil, unsupported("--report-unused-dismissals over a project without a source config")
	}
	ownNotes := 0
	second, err := scanCheck(c.Options, func(options *lwconfig.CheckOptions) error {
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
			return nil, unsupported("an incomplete scan while checking unused dismissals")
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
	return &dismissalReport{unused: c.findUnusedDismissals(pillars, sites), stderr: stderr.String()}, nil
}

// dismissalFiles is projectFiles: Git's listing, so ignored folders stay out, or a plain walk outside a checkout.
func (c *Context) dismissalFiles() []string {
	directory := c.check.Directory
	defer scanservice.EnableGit()()
	files, listed := system.ListNonLinkFiles(directory)
	if !listed {
		files, _ = system.ListFiles(c.Session.FS(), system.NormalizeSlashes(directory), nil, nil, nil, nil)
	}
	for index, file := range files {
		files[index] = c.Env.Path.Resolve(c.Env.Cwd, directory, file)
	}
	return files
}

func (c *Context) findUnusedDismissals(pillars []string, sites []reportedSite) []unusedDismissal {
	check := c.check
	sitesByFile := map[string][]reportedSite{}
	for _, site := range sites {
		sitesByFile[site.file] = append(sitesByFile[site.file], site)
	}
	unused := []unusedDismissal{}
	for _, file := range c.dismissalFiles() {
		relative := c.Env.RelativePosix(check.Directory, file)
		if !dismissalSourceFile.MatchString(file) || dismissalDeclarationFile.MatchString(file) ||
			// Tests are treated differently by many rules, so a comment there cannot be judged from the scan alone.
			sharedmisc.TestPathKindInProject(c.Session.FS(), relative, nil) != "" ||
			check.Settings.IsIgnored(check.Directory, file, false) {
			continue
		}
		contents, readable := c.Env.Sources.Read(file)
		if !readable {
			continue
		}
		for _, directive := range c.Env.ListReviewDirectives(file, contents) {
			rule := directive.RuleID
			// Per file: an override can turn the rule off for this file while it runs elsewhere.
			pillar := lwconfig.PillarOfRule(rule)
			if pillar == "" || !slices.Contains(pillars, pillar) || slices.Contains(check.Values.Ignore, rule) ||
				!check.Settings.MayEnableRule(rule) || !check.Settings.IsRuleEnabled(rule, check.Directory, file) {
				continue
			}
			// A file-level finding is reported on line 1, where the comment is line 1 itself.
			used := slices.ContainsFunc(sitesByFile[file], func(site reportedSite) bool {
				return site.ruleID == rule && (site.line == float64(directive.Line+1) || (directive.Line == 1 && site.line == 1))
			})
			if !used {
				unused = append(unused, unusedDismissal{dismissedRule: rule, file: relative, line: directive.Line})
			}
		}
	}
	slices.SortStableFunc(unused, func(left, right unusedDismissal) int {
		if order := jskit.LocaleCompare(left.file, right.file); order != 0 {
			return order
		}
		return left.line - right.line
	})
	return unused
}
