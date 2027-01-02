package text

import (
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reviewcomment"
)

// MaintValues are the `loadwise maint` command-line values its report reads. A nil pointer is an absent option.
type MaintValues struct {
	Config            *string
	LoadwiseConfig    *string
	Workspace         []string
	Ignore            []string
	Engine            string
	Staged            bool
	ChangedSince      *string
	IncludeContextual bool
}

// MaintOptions are the inputs of printScanReport besides the report.
type MaintOptions struct {
	// Format is "text", "json", or a format Render handles.
	Format string
	// Root is the scanned project directory, Cwd the working directory: text output prints locations relative to
	// Cwd so terminal links resolve from the shell.
	Root string
	Cwd  string
	// Directory is the directory argument as given ("" when absent); it is part of the fix command.
	Directory string
	Values    MaintValues
	// Baseline is the baseline result, nil without --baseline.
	Baseline *Baseline
	// PolicyHasBoundaries is policy.boundaries.length > 0.
	PolicyHasBoundaries bool
	// ChangedLines selects the terse report of --staged and --changed-since.
	ChangedLines      bool
	CheckChangedLines ChangedLineCheck
	// NoEnforcedFindings uses the same policy decision as the checker exit code.
	NoEnforcedFindings bool
	// Windows quotes copyable arguments for PowerShell and resolves paths as win32 does.
	Windows bool
	// ReviewPlace tells where a review comment above a finding would stand; nil means ordinary code.
	ReviewPlace func(finding *jsv.Object) reviewcomment.Place
	// Render renders the other structured formats; nil prints nothing for them.
	Render Renderer
}

// MaintOutput is printScanReport, the maintainability report: what it prints, and the signals reportTextFindings
// sends for a text report. A structured format first attaches each finding's generic example and its fixable flag,
// changing report's findings as JavaScript does.
func MaintOutput(report *jsv.Object, options MaintOptions) (string, Signals) {
	var out output
	findings := findingsOf(report)
	switch {
	case options.Format != "text":
		for _, finding := range findings {
			if example := maintExample(jsString(finding.Get("ruleId"))); example != nil {
				finding.Set("example", jsv.Clone(example))
			}
			finding.Set("fixable", truthy(finding, "fix"))
		}
		if options.Format == "json" {
			out.line(jsv.MustStringify(report, 2))
		} else if options.Render != nil {
			rendered := options.Render(options.Format, []Entry{{Pillar: "maintainability", Root: options.Root, Report: report}})
			if rendered != "" {
				out.line(rendered)
			}
		}
		return out.String(), Signals{}
	case options.ChangedLines:
		findings = changedFixGuidance(findings, options.CheckChangedLines)
		// Contract findings remain visible even when they carry a contextual reason.
		contracts := data.Get().Rules.Pillars["maintainability"].ContractRules
		shown, review := findingSections(findings, options.Values.IncludeContextual, contracts)
		command := MaintFixCommand(options.Directory, options.Values, options.Windows)
		printMaintChangedFindings(shown, options, command, out.safe)
		printChangedReview(review, command, " --fix --only ", hasFix, out.safe)
		printReportNotes(report, options.Values.IncludeContextual, out.safe)
		if options.Baseline != nil {
			out.lines(BaselineNoteLines(*options.Baseline), out.line)
		}
		return out.String(), reportSignals(findings, shown, options.ReviewPlace)
	default:
		printMaintTextReport(&out, report, findings, options)
	}
	return out.String(), textSignals(findings, options.ReviewPlace)
}

// MaintFixCommand is the maintainability fixAllCommand: the same directory and policy make `--fix --only` rescan what
// was reported, so the ids it is given still match.
func MaintFixCommand(directory string, values MaintValues, windows bool) string {
	inputs := []string{}
	if directory != "" && directory != "." {
		// The Node launcher treats a bare "agent" as a maint subcommand.
		if directory == "agent" || strings.HasPrefix(directory, "-") {
			directory = "./" + directory
		}
		inputs = append(inputs, directory)
	}
	if values.Config != nil {
		inputs = append(inputs, OptionArguments("--config", *values.Config)...)
	}
	if values.LoadwiseConfig != nil {
		inputs = append(inputs, OptionArguments("--loadwise-config", *values.LoadwiseConfig)...)
	}
	for _, workspace := range values.Workspace {
		inputs = append(inputs, OptionArguments("--workspace", workspace)...)
	}
	for _, rule := range values.Ignore {
		inputs = append(inputs, "--ignore", rule)
	}
	if values.Engine == "go" {
		inputs = append(inputs, "--engine", "go")
	}
	if values.Staged {
		inputs = append(inputs, "--staged")
	}
	if values.ChangedSince != nil {
		inputs = append(inputs, "--changed-since", *values.ChangedSince)
	}
	parts := []string{"npx loadwise maint"}
	for _, input := range inputs {
		parts = append(parts, QuoteArgument(input, windows))
	}
	return strings.Join(parts, " ")
}

var maintExamples = sync.OnceValue(func() map[string]*jsv.Object {
	examples := map[string]*jsv.Object{}
	for ruleID, raw := range data.Get().Examples.Maintainability {
		value, err := jsv.Parse(string(raw))
		if err != nil {
			panic("finish/text: maintainability example " + ruleID + ": " + err.Error())
		}
		examples[ruleID] = objectOf(value)
	}
	return examples
})

func maintExample(ruleID string) *jsv.Object { return maintExamples()[ruleID] }

func relatedSites(finding *jsv.Object) []*jsv.Object {
	items, _ := finding.Get("related").([]any)
	sites := make([]*jsv.Object, len(items))
	for index, item := range items {
		sites[index] = objectOf(item)
	}
	return sites
}

type maintPrinter struct {
	out          *output
	fixCommand   string
	location     func(site *jsv.Object) string
	printedRules map[string]bool
}

// fixOnce prints each rule's example once, so output stays short when many findings share a rule.
func (p *maintPrinter) fixOnce(ruleID string) {
	example := maintExample(ruleID)
	if example == nil || p.printedRules[ruleID] {
		return
	}
	p.printedRules[ruleID] = true
	p.out.line("  Example (generic, adapt it to this code):")
	before, _ := example.Array("before")
	for _, line := range before {
		p.out.line("    - " + jsString(line))
	}
	after, _ := example.Array("after")
	for _, line := range after {
		p.out.line("    + " + jsString(line))
	}
}

func (p *maintPrinter) finding(finding *jsv.Object) {
	print := p.out.safe
	print(p.location(finding) + " [" + jsString(finding.Get("ruleId")) + " #" + jsString(finding.Get("id")) + "] " +
		jsString(finding.Get("impactLevel")) + ": " + jsString(finding.Get("message")))
	if reason := finding.Get("contextualReason"); jsv.Truthy(reason) {
		print("  " + jsString(reason))
	}
	for _, site := range relatedSites(finding) {
		print("  " + p.location(site))
	}
	if fix := finding.Get("fix"); jsv.Truthy(fix) {
		for _, line := range fixLines(objectOf(fix), false) {
			print(line)
		}
	} else {
		p.fixOnce(jsString(finding.Get("ruleId")))
	}
	if reviewsFix(finding) {
		print("  After individual review: " + p.fixCommand + " --fix --only " + jsString(finding.Get("id")))
	}
}

// group prints the shared reason once, then each location with its own details one level further in.
func (p *maintPrinter) group(group []*jsv.Object) {
	print := p.out.safe
	first := group[0]
	print("[" + jsString(first.Get("ruleId")) + "] " + jsString(first.Get("impactLevel")) + ": " +
		jsString(first.Get("message")) + contextSuffix(first) + " (" + jskit.NumberToString(float64(len(group))) + " findings)")
	withoutFix := false
	for _, finding := range group {
		print("  " + p.location(finding) + " #" + jsString(finding.Get("id")))
		for _, site := range relatedSites(finding) {
			print("    " + p.location(site))
		}
		if fix := finding.Get("fix"); jsv.Truthy(fix) {
			for _, line := range fixLines(objectOf(fix), false) {
				print("  " + line)
			}
		} else {
			withoutFix = true
		}
		if reviewsFix(finding) {
			print("    After individual review: " + p.fixCommand + " --fix --only " + jsString(finding.Get("id")))
		}
	}
	if withoutFix {
		p.fixOnce(jsString(first.Get("ruleId")))
	}
}

func printMaintTextReport(out *output, report *jsv.Object, findings []*jsv.Object, options MaintOptions) {
	paths := pathFlavor(options.Windows)
	printer := &maintPrinter{
		out:          out,
		fixCommand:   MaintFixCommand(options.Directory, options.Values, options.Windows),
		printedRules: map[string]bool{},
		location: func(site *jsv.Object) string {
			file := field(site, "file")
			shown := jsString(file)
			if jsv.Truthy(file) {
				shown = paths.RelativePosix(options.Cwd, options.Cwd, paths.Resolve(options.Cwd, options.Root, shown))
			}
			return shown + ":" + jsString(field(site, "line")) + ":" + jsString(field(site, "column"))
		},
	}
	PrintFindingSections(findings, options.Values.IncludeContextual, func(shown []*jsv.Object) {
		for _, group := range groupByReason(shown) {
			if len(group) == 1 {
				printer.finding(group[0])
			} else {
				printer.group(group)
			}
		}
	}, out.safe)
	mode := jsString(report.Get("mode"))
	files := report.Get("graphFiles")
	if mode == "source" {
		files = report.Get("scannedFiles")
	}
	out.safe(jsString(files) + " " + mode + " file(s), " + jskit.NumberToString(float64(len(findings))) + " finding(s), " +
		jsString(report.Get("contractFindingCount")) + " contract finding(s).")
	if count := report.Get("contextualFindingCount"); jsv.Truthy(count) && !options.Values.IncludeContextual {
		out.safe(HiddenFindingsLine(count))
	}
	if note := warningNote(findings); note != "" {
		out.safe(note)
	}
	if options.Baseline != nil {
		out.lines(BaselineNoteLines(*options.Baseline), out.safe)
	}
	dependencyFiles, dependencyKnown := report.Number("dependencyFiles")
	scannedFiles, scannedKnown := report.Number("scannedFiles")
	if mode == "source" && options.PolicyHasBoundaries && dependencyKnown && scannedKnown && dependencyFiles < scannedFiles {
		out.safe("Source dependency analysis covered " + jsString(report.Get("dependencyFiles")) +
			" JS/TS files. Use --graph for additional language boundaries.")
	}
	ids := fixableIDs(findings, reviewMarked, hasFix)
	if mode == "source" && len(ids) > 0 {
		out.safe("Fix all: " + printer.fixCommand + " --fix --only " + joinValues(ids, ","))
	}
}

// printMaintChangedFindings is the maintainability changed-lines report (also what the git hook prints).
func printMaintChangedFindings(findings []*jsv.Object, options MaintOptions, fixCommand string, print func(string)) {
	allErrorsFixable := true
	for _, finding := range findings {
		print(jsString(finding.Get("file")) + ":" + jsString(finding.Get("line")) + " [" + jsString(finding.Get("ruleId")) +
			" #" + jsString(finding.Get("id")) + "] " + jsString(finding.Get("impactLevel")) + ": " + jsString(finding.Get("message")))
		if hasFix(finding) {
			printChangedFix(finding, fixCommand+" --fix --only ", print)
		} else if finding.Get("level") != "warn" {
			allErrorsFixable = false
		}
		if supportsReviewDirective(finding, options.Windows) {
			print("  dismiss: " + dismissComment(finding, "//", options.ReviewPlace))
		}
	}
	ids := fixableIDs(findings, needsFixReview, hasFix)
	if len(ids) > 1 {
		print("Fix all: " + fixCommand + " --fix --only " + joinValues(ids, ","))
	}
	if len(findings) > 0 {
		print(changedFindingsSummary(findings, allErrorsFixable, options.NoEnforcedFindings))
	}
}
