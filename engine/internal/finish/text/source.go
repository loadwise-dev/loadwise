package text

import (
	"sort"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reviewcomment"
)

// SourceOptions are the values printSourceOutput and printSourceReport read.
type SourceOptions struct {
	// Format is resolveFormat(values): "text", "json", or a format Render handles.
	Format string
	// Watch prints JSON on one line.
	Watch bool
	// FixCommand is the checker's command prefix for fix lines ("npx loadwise perf -p ."); "" prints none.
	FixCommand string
	// IncludeContextual is values['include-contextual']: show contextual findings under their own heading.
	IncludeContextual bool
	// FailOn is values['fail-on'].
	FailOn string
	// ChangedLines selects the terse report of --staged and --changed-since.
	ChangedLines bool
	// Baseline is the baseline result, nil without --baseline.
	Baseline *Baseline
	// Pillar names the report for Render: "performance", "reliability", "accessibility" or "security".
	Pillar string
	// Root is the working directory finding paths are relative to; RepositoryDirectory is values.projectDirectory.
	Root                string
	RepositoryDirectory string
	// Incomplete is the security dependency-coverage gap, passed to Render as incomplete coverage.
	Incomplete string
	// ReviewPlace tells where a review comment above a finding would stand; nil means ordinary code.
	ReviewPlace func(finding *jsv.Object) reviewcomment.Place
	// Render renders the other structured formats; nil prints nothing for them.
	Render Renderer
}

// SourcePillarOutput is printSourceOutput for performance, reliability and accessibility: what the checker prints
// for result, and the signals reportTextFindings sends for a text report.
func SourcePillarOutput(result *jsv.Object, options SourceOptions) (string, Signals) {
	var out output
	findings := findingsOf(result)
	switch {
	case options.Format == "json":
		out.line(stringifyReport(result, options.Watch))
	case options.Format != "text":
		renderStructured(&out, options, result, nil)
	case options.ChangedLines:
		printChangedFindings(findings, options, slashComment, reviewMarked, out.safe)
		if options.Baseline != nil {
			out.lines(BaselineNoteLines(*options.Baseline), out.line)
		}
	default:
		printFullReport(result, findings, options, out.safe)
	}
	if note := warningNote(findings); note != "" && options.Format == "text" && !options.ChangedLines {
		out.line(note)
	}
	if options.Format != "text" {
		return out.String(), Signals{}
	}
	return out.String(), textSignals(findings, options.ReviewPlace)
}

func stringifyReport(report *jsv.Object, watch bool) string {
	indent := 2
	if watch {
		indent = 0
	}
	return jsv.MustStringify(report, indent)
}

func renderStructured(out *output, options SourceOptions, report *jsv.Object, coverage *jsv.Object) {
	if options.Render == nil {
		return
	}
	rendered := options.Render(options.Format, []Entry{{
		Pillar:              options.Pillar,
		Root:                options.Root,
		RepositoryDirectory: options.RepositoryDirectory,
		Report:              report,
		Coverage:            coverage,
	}})
	if rendered != "" {
		out.line(rendered)
	}
}

type findingGroup struct {
	title    string
	findings []*jsv.Object
}

// findingGroups is one titled group per monorepo package that has findings, the innermost package owning a nested
// folder's files; a plain project prints one untitled group.
func findingGroups(packages jsv.Value, findings []*jsv.Object) []findingGroup {
	if !jsv.Truthy(packages) {
		return []findingGroup{{findings: findings}}
	}
	list, _ := packages.([]any)
	type owner struct{ name, directory string }
	owners := make([]owner, len(list))
	for index, item := range list {
		object := objectOf(item)
		owners[index] = owner{jsString(field(object, "name")), jsString(field(object, "directory"))}
	}
	var groups []*findingGroup
	groupByDirectory := make(map[string]*findingGroup, len(owners))
	for _, current := range owners {
		title := current.name + " (" + current.directory + ")"
		if group, ok := groupByDirectory[current.directory]; ok {
			group.title = title
			continue
		}
		group := &findingGroup{title: title}
		groupByDirectory[current.directory] = group
		groups = append(groups, group)
	}
	byLength := append([]owner(nil), owners...)
	sort.SliceStable(byLength, func(left, right int) bool {
		return jskit.Length(byLength[left].directory) > jskit.Length(byLength[right].directory)
	})
	unowned := &findingGroup{title: "other files"}
	fallback := groupByDirectory["."]
	if fallback == nil {
		fallback = unowned
	}
	for _, finding := range findings {
		file, isText := finding.Get("file").(string)
		target := fallback
		for _, current := range byLength {
			if isText && current.directory != "." && strings.HasPrefix(file, current.directory+"/") {
				target = groupByDirectory[current.directory]
				break
			}
		}
		target.findings = append(target.findings, finding)
	}
	var shown []findingGroup
	for _, group := range append(groups, unowned) {
		if len(group.findings) > 0 {
			shown = append(shown, *group)
		}
	}
	return shown
}

func printFullReport(result *jsv.Object, findings []*jsv.Object, options SourceOptions, print func(string)) {
	PrintFindingSections(findings, options.IncludeContextual, func(shown []*jsv.Object) {
		for _, group := range findingGroups(result.Get("packages"), shown) {
			if group.title != "" {
				print("-- " + group.title + " --")
			}
			printFindings(group.findings, options.FixCommand, print)
		}
	}, print)
	print(checkedSummary(result, findings, options.FailOn))
	if coverage := result.Get("standaloneCoverage"); jsv.Truthy(coverage) {
		object := objectOf(coverage)
		print("Standalone reliability checks: " + jsString(field(object, "checked")) + " included above, " +
			jsString(field(object, "skipped")) + " skipped, " + jsString(field(object, "excluded")) + " excluded.")
	}
	printReportNotes(result, options.IncludeContextual, print)
	if options.Baseline != nil {
		for _, line := range BaselineNoteLines(*options.Baseline) {
			print(line)
		}
	}
	printFixAll(findings, options.FixCommand, reviewMarked, print)
}

func checkedSummary(result *jsv.Object, findings []*jsv.Object, failOn string) string {
	summary := jsString(result.Get("scannedFiles")) + " file(s) checked, " +
		jskit.NumberToString(float64(len(findings))) + " finding(s)"
	if failOn == "contract" {
		return summary + ", " + jsString(result.Get("contractFindingCount")) + " enforced by --fail-on contract."
	}
	return summary + "."
}

// printReportNotes prints the hidden contextual findings and skipped unproven rules notes.
func printReportNotes(result *jsv.Object, includeContextual bool, print func(string)) {
	if count := result.Get("contextualFindingCount"); jsv.Truthy(count) && !includeContextual {
		print(HiddenFindingsLine(count, true))
	}
	if truthy(result, "skippedUnprovenRules") {
		print(data.Get().Rules.SkippedRulesNote)
	}
}

func printFixAll(findings []*jsv.Object, fixCommand string, needsReview func(*jsv.Object) bool, print func(string)) {
	ids := fixableIDs(findings, needsReview, markedFixable)
	if fixCommand != "" && len(ids) > 0 {
		print("Fix all: " + fixCommand + " --fix --only " + joinValues(ids, ","))
	}
}

// printChangedFindings is the terse report of changed-lines mode: where each finding is, what it says, then the
// exact command to fix or dismiss it. dismissPrefix is the comment marker of the finding's file.
func printChangedFindings(findings []*jsv.Object, options SourceOptions, dismissPrefix func(*jsv.Object) string,
	needsReview func(*jsv.Object) bool, print func(string)) {
	fixCommand := options.FixCommand
	for _, finding := range findings {
		print(jsString(finding.Get("file")) + ":" + jsString(finding.Get("line")) + " " + FindingLabel(finding) + " " +
			jsString(finding.Get("impactLevel")) + ": " + jsString(finding.Get("message")))
		if fixCommand != "" && truthy(finding, "fixable") {
			print("  fix:     " + fixCommand + " --id " + jsString(finding.Get("id")))
		}
		print("  dismiss: " + dismissComment(finding, dismissPrefix(finding), options.ReviewPlace))
	}
	ids := fixableIDs(findings, needsReview, markedFixable)
	if fixCommand != "" && len(ids) > 1 {
		print("Fix all: " + fixCommand + " --id " + joinValues(ids, ","))
	}
	if len(findings) > 0 {
		print(jskit.NumberToString(float64(len(findings))) +
			" new finding(s) in changed lines. Apply fixes, then `git add` the files and commit again.")
	} else {
		print("No new findings in changed lines.")
	}
}

func slashComment(*jsv.Object) string { return "//" }

// dismissComment is the review comment that works on the line above the finding.
func dismissComment(finding *jsv.Object, prefix string, placeOf func(*jsv.Object) reviewcomment.Place) string {
	words := jsString(finding.Get("ruleId")) + " -- <reason>"
	if placeOf != nil {
		if place := placeOf(finding); place != reviewcomment.Statement {
			return place.Suggest(words)
		}
	}
	return prefix + " " + reviewcomment.Marker + " " + words
}
