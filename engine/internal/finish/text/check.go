package text

import (
	"slices"
	"strings"
	"unicode"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reviewcomment"
)

const (
	invalidInputCode       = 2
	thresholdMetCode       = 1
	ttyFindingCapThreshold = 15
	ttyMaxLinesPerChecker  = 35
	// noSourceConfigReason is the coverage reason of a source checker skipped for lack of a tsconfig or jsconfig.
	noSourceConfigReason        = "no-source-config"
	skippedCheckerNextStep      = "To include the skipped checkers, run loadwise from the folder that holds the tsconfig.json or jsconfig.json, or add one to the project."
	missingConfigNextStep       = "To include the skipped files, add a tsconfig.json to the project."
	inferredProjectFixGuidance  = "To apply fixes, select an individual project or declare its workspace in the root manifest."
	perCheckerBulkFixExpression = `(?m)^Fix all: npx loadwise (?:` +
		`(?:perf|rel|maint|sec|a11y) [^\r\n]*--fix --only|fix --only (?:perf|rel|sec|a11y) [^\r\n]*--id` +
		`) [0-9a-f]{12}(?:-\d+)?(?:,[0-9a-f]{12}(?:-\d+)?)*\r?\n`
)

// perCheckerBulkFix matches a checker's own "Fix all" line, which the combined report replaces with its preview.
var perCheckerBulkFix = regexp.MustCompile(perCheckerBulkFixExpression)

// withoutBulkFix removes the perCheckerBulkFix lines. They close a report, so the expression starts at the first line
// that can hold one instead of walking the whole text.
func withoutBulkFix(text string) string {
	first := strings.Index(text, "Fix all: npx loadwise ")
	if first == -1 {
		return text
	}
	lineStart := strings.LastIndexByte(text[:first], '\n') + 1
	return text[:lineStart] + perCheckerBulkFix.ReplaceAllString(text[lineStart:], "")
}

// Checker is one checker `loadwise check` runs (PillarDefinition without its functions).
type Checker struct {
	// Name is the subcommand: perf, rel, maint, sec or a11y.
	Name string
	// Title is the section title: Performance, Reliability, ...
	Title string
	// JSONKey is the report key: performance, reliability, ...
	JSONKey string
}

// ChildRun is what a checker run left behind (ChildRun); a nil *ChildRun is a checker skipped for lack of a source
// configuration.
type ChildRun struct {
	Code              int
	Stdout            string
	Stderr            string
	HasAutomaticFixes bool
	// ReviewStderr keeps one checker's notes when the CLI prints a shared stream.
	ReviewStderr *string `json:"-"`
	// ReviewPlaces are the places of findings where a `//` comment would not work.
	ReviewPlaces []reviewcomment.Place
	// FindingCount is the text report's finding count, nil when the checker sent none.
	FindingCount *int
	// NotApplicable is the reason the checker does not apply ("no-frontend-sources", "no-supported-sources"), or "".
	NotApplicable string
	// ScriptsLeftOut is true for a report without some JavaScript or TypeScript files, for lack of a configuration.
	ScriptsLeftOut bool
}

func checkerFailed(run *ChildRun) bool {
	return run != nil && run.Code != 0 && run.Code != thresholdMetCode
}

func compactCheckerStatus(run *ChildRun) string {
	if run == nil {
		return "skipped"
	}
	if run.NotApplicable != "" {
		return "skipped (" + strings.ReplaceAll(run.NotApplicable, "-", " ") + ")"
	}
	if run.FindingCount == nil {
		if checkerFailed(run) {
			return "failed"
		}
		return "count unavailable"
	}
	count := *run.FindingCount
	status := jskit.NumberToString(float64(count)) + " finding"
	if count != 1 {
		status += "s"
	}
	if checkerFailed(run) || run.ScriptsLeftOut {
		status += " (incomplete)"
	}
	return status
}

// CheckValues are the `loadwise check` command-line values its report reads. A nil pointer is an absent option.
type CheckValues struct {
	Staged            bool
	Uncommitted       bool
	ChangedSince      *string
	Workspace         []string
	Config            *string
	Online            bool
	IncludeContextual bool
	MinImpact         *string
	Ignore            []string
	Only              *string
	Skip              *string
}

// CheckOptions are the parsed options of `loadwise check` its report reads, plus the facts about the project the
// caller knows from its inventory (JavaScript re-walks the project and runs git for them).
type CheckOptions struct {
	// ProjectPath is the scanned directory relative to the working directory, both with symlinks resolved, with
	// forward slashes; "." for the working directory itself.
	ProjectPath   string
	Selected      []Checker
	Values        CheckValues
	BaselineRead  bool
	BaselineWrite bool
	// Windows quotes copyable arguments for PowerShell and treats drive paths as absolute.
	Windows bool
	// Columns is the terminal width; 0 when stdout is not a terminal.
	Columns int
	// Color enables ANSI terminal styling (supportsColor of lib/shared/system/terminal-style.ts).
	Color bool
	// Verbose disables automatic TTY truncation when many findings are reported.
	Verbose bool

	// UsesReadOnlyProjects is usesReadOnlyProjects(options): a source checker runs, no --config or --workspace was
	// given, and the directory holds conventional (inferred) projects.
	UsesReadOnlyProjects bool
	// CompleteFixCoverage is hasCompleteFixCoverage(options): a fix run would see every source (no workspace package
	// or nested project lacks a usable config). Only read when a preview command would be printed.
	CompleteFixCoverage bool
	// HasProjectConfig is Boolean(projectConfig(directory)): the directory has a tsconfig.json or jsconfig.json.
	HasProjectConfig bool
	// HasNoScripts is true when the directory holds no JavaScript or TypeScript file, and HasNoNestedConfig when no
	// folder below it has a tsconfig.json or jsconfig.json. Only read when a checker or files were skipped.
	HasNoScripts      bool
	HasNoNestedConfig bool
}

// skippedReason is why a checker without a run was skipped.
func (options CheckOptions) skippedReason() string {
	if options.HasNoScripts {
		return "no JavaScript or TypeScript files"
	}
	return "no tsconfig.json or jsconfig.json"
}

// skippedNextStep is how to check what was skipped, or "" when nothing is missing. filesOnly is true when every checker
// ran and only files were left out.
func (options CheckOptions) skippedNextStep(filesOnly bool) string {
	switch {
	case options.HasProjectConfig || options.HasNoScripts:
		return ""
	case filesOnly || options.HasNoNestedConfig:
		return missingConfigNextStep
	}
	return skippedCheckerNextStep
}

// ScanScope is printScanScope: the optional action line, the scope, and the checkers, ahead of the checkers' output.
func ScanScope(options CheckOptions, action string) string {
	var out output
	scope := "all files"
	switch values := options.Values; {
	case values.Staged:
		scope = "staged lines"
	case values.Uncommitted:
		scope = "uncommitted changes"
	case values.ChangedSince != nil && *values.ChangedSince != "":
		scope = "changed since " + *values.ChangedSince
	}
	workspace := ""
	if len(options.Values.Workspace) > 0 {
		workspace = " | Workspaces: " + strings.Join(options.Values.Workspace, ", ")
	}
	config := ""
	if options.Values.Config != nil {
		config = " | Config: " + *options.Values.Config
	}
	scopeLine := "Scope: " + options.ProjectPath + " (" + scope + ")" + workspace + config
	if action != "" {
		out.line(action)
	}
	printable := strings.NewReplacer("\r", `\r`, "\n", `\n`, "\t", `\t`).Replace(scopeLine)
	out.line(TerminalSafe(strings.Map(func(character rune) rune {
		if isFormatCharacter(character) {
			return 0xFFFD
		}
		return character
	}, printable)))
	names := make([]string, len(options.Selected))
	for index, checker := range options.Selected {
		names[index] = checker.Name
	}
	out.line("Checkers: " + strings.Join(names, ", ") + "\n")
	return out.String()
}

// PreviewCommand is previewCommand: the `npx loadwise fix` command that previews the automatic fixes of this scan,
// or false when the scan's filters cannot be repeated by it.
func PreviewCommand(options CheckOptions) (string, bool) {
	values := options.Values
	if values.Online || values.IncludeContextual || values.MinImpact != nil || len(values.Ignore) > 0 ||
		options.BaselineRead || options.BaselineWrite {
		return "", false
	}
	target := options.ProjectPath
	var args []string
	if target != "." {
		if strings.HasPrefix(target, ".") || pathFlavor(options.Windows).IsAbsolute(target) {
			args = append(args, target)
		} else {
			args = append(args, "./"+target)
		}
	}
	if values.Only != nil || values.Skip != nil {
		names := make([]string, len(options.Selected))
		for index, checker := range options.Selected {
			names[index] = checker.Name
		}
		args = append(args, "--only", strings.Join(names, ","))
	}
	if values.Config != nil {
		args = append(args, OptionArguments("--config", *values.Config)...)
	}
	for _, workspace := range values.Workspace {
		args = append(args, OptionArguments("--workspace", workspace)...)
	}
	switch {
	case values.Staged:
		args = append(args, "--staged")
	case values.Uncommitted:
		args = append(args, "--uncommitted")
	case values.ChangedSince != nil:
		args = append(args, OptionArguments("--changed-since", *values.ChangedSince)...)
	}
	parts := []string{"npx", "loadwise", "fix"}
	for _, arg := range args {
		if strings.IndexFunc(arg, isControlOrFormat) >= 0 {
			return "", false
		}
		parts = append(parts, QuoteArgument(arg, options.Windows))
	}
	return strings.Join(parts, " "), true
}

// CheckText is printCheckTextReport: each checker's section, then the next step and the total. It returns what
// JavaScript writes to stdout and to stderr (the checkers' notes).
func CheckText(options CheckOptions, runs []*ChildRun, exitCode int) (stdout string, stderr string) {
	var out, errors strings.Builder
	hasAutomaticFixes, complete := false, exitCode != invalidInputCode
	for _, run := range runs {
		hasAutomaticFixes = hasAutomaticFixes || (run != nil && run.HasAutomaticFixes)
		complete = complete && run != nil && !run.ScriptsLeftOut
	}
	readOnly := hasAutomaticFixes && options.UsesReadOnlyProjects
	preview, hasPreview := "", false
	if hasAutomaticFixes && complete && !readOnly {
		preview, hasPreview = PreviewCommand(options)
	}
	if hasPreview && !options.CompleteFixCoverage {
		complete, preview, hasPreview = false, "", false
	}
	totalFindings := 0
	for _, run := range runs {
		if run != nil && run.FindingCount != nil {
			totalFindings += *run.FindingCount
		}
	}
	ttyCompact := options.Columns > 0 && !options.Verbose && totalFindings > ttyFindingCapThreshold
	if ttyCompact {
		out.WriteString(StyleSectionHeader("Summary", options.Color) + "\n")
		for index, checker := range options.Selected {
			out.WriteString("  " + checker.Title + ": " + compactCheckerStatus(runAt(runs, index)) + "\n")
		}
		out.WriteByte('\n')
	}
	printedSection, skippedUnproven := false, false
	count := 0
	for index, checker := range options.Selected {
		run := runAt(runs, index)
		if run == nil {
			if printedSection {
				out.WriteByte('\n')
			}
			printedSection = false
			out.WriteString(checker.Title + " skipped (" + options.skippedReason() + ").\n")
			continue
		}
		if printedSection || index > 0 && runAt(runs, index-1) == nil {
			out.WriteByte('\n')
		}
		printedSection = true
		if run.FindingCount != nil {
			count += *run.FindingCount
		}
		if run.NotApplicable != "" {
			out.WriteString(checker.Title + " skipped (" + strings.ReplaceAll(run.NotApplicable, "-", " ") + ").\n")
		} else {
			out.WriteString(StyleSectionHeader(checker.Title, options.Color) + "\n")
			maxLines := 0
			if ttyCompact {
				maxLines = ttyMaxLinesPerChecker
			}
			layout := sectionLayout{hideBulkFix: hasPreview || !complete, columns: options.Columns, color: options.Color, maxLines: maxLines}
			skippedUnproven = writeSection(&out, checker.Title, run, layout) || skippedUnproven
			if run.ScriptsLeftOut {
				out.WriteString("Some JavaScript or TypeScript files were not checked (" + options.skippedReason() + ").\n")
			}
		}
		errors.WriteString(TerminalSafe(run.Stderr))
	}
	if count > 0 && !options.BaselineWrite {
		out.WriteString("\nFor supported source findings, add // loadwise-reviewed <rule-id> -- <reason> on the line above. ")
		for _, other := range []struct {
			place reviewcomment.Place
			where string
		}{{reviewcomment.Children, "Between JSX children"}, {reviewcomment.Markup, "In Vue and HTML templates"}} {
			needed := func(run *ChildRun) bool { return run != nil && slices.Contains(run.ReviewPlaces, other.place) }
			if slices.ContainsFunc(runs, needed) {
				out.WriteString(other.where + ", write " + other.place.Suggest("<rule-id> -- <reason>") + " instead. ")
			}
		}
		out.WriteString("To disable a rule, set it to \"off\" in the checker's rules config.\n")
	}
	switch {
	case hasPreview:
		out.WriteString("\nPreview automatic fixes:\n" + preview + "\n")
	case readOnly:
		out.WriteString("\n" + inferredProjectFixGuidance + "\n")
	case hasAutomaticFixes && complete:
		out.WriteString("\nUse the fix commands shown above to keep this scan’s filters.\n")
	case hasAutomaticFixes:
		out.WriteString("\nResolve the incomplete scan before previewing automatic fixes.\n")
	case complete && exitCode == thresholdMetCode:
		out.WriteString("\nReview the findings above. Run npx loadwise explain <rule-id> for rule details.\n")
	}
	if len(options.Selected) > 1 && !options.BaselineWrite {
		plural, scope := "s", "."
		if count == 1 {
			plural = ""
		}
		if !complete || slices.ContainsFunc(runs, func(run *ChildRun) bool { return run != nil && run.ScriptsLeftOut }) {
			scope = " reported (scan incomplete)."
		}
		out.WriteString("\nTotal: " + jskit.NumberToString(float64(count)) + " finding" + plural + scope + "\n")
	}
	if skippedUnproven {
		out.WriteString("Unproven rules were not run. Run loadwise check --all-findings to include them.\n")
	}
	if ttyCompact {
		out.WriteString("Tip: use --verbose for full output, --format grouped, --format compact, or --format html --open.\n")
	}
	skippedChecker, leftOutFiles := false, false
	for index := range options.Selected {
		run := runAt(runs, index)
		skippedChecker = skippedChecker || run == nil
		leftOutFiles = leftOutFiles || run != nil && run.ScriptsLeftOut
	}
	if nextStep := options.skippedNextStep(!skippedChecker); (skippedChecker || leftOutFiles) && nextStep != "" {
		out.WriteString("\n" + nextStep + "\n")
	}
	return out.String(), errors.String()
}

func runAt(runs []*ChildRun, index int) *ChildRun {
	if index < len(runs) {
		return runs[index]
	}
	return nil
}

type sectionLayout struct {
	hideBulkFix bool
	columns     int
	color       bool
	maxLines    int
}

func truncateSectionText(lines []string, maxLines, summaryStart int) string {
	count := len(lines)
	if count > 0 && lines[count-1] == "" {
		count--
	}
	if maxLines <= 0 || count <= maxLines {
		return strings.Join(lines, "\n")
	}
	// Reserve space for the checker's counts and filter notes, without letting a long tail defeat the cap.
	var summary string
	if summaryStart >= 0 && count-summaryStart <= maxLines/2 {
		summary = strings.Join(lines[summaryStart:count], "\n") + "\n"
		maxLines -= count - summaryStart
	}
	cut := maxLines
	for i := maxLines; i >= maxLines/2; i-- {
		if strings.TrimSpace(lines[i-1]) == "" {
			cut = i - 1
			break
		}
	}
	if cut <= 0 {
		cut = maxLines
	}
	return strings.Join(lines[:cut], "\n") + "\n  ... output truncated for terminal readability (use --verbose for full output)\n" + summary
}

// writeSection is printSection after its header: the checker's text laid out for the combined report.
func writeSection(out *strings.Builder, title string, run *ChildRun, layout sectionLayout) bool {
	if checkerFailed(run) && jsTrimmedEmpty(run.Stdout) {
		out.WriteString("No result: the " + jskit.ToLowerCase(title) + " checker failed (exit code " +
			jskit.NumberToString(float64(run.Code)) + "); see the notes below.\n")
		return false
	}
	// Match whole lines from Windows checkers before extracting coverage notes and wrapping findings.
	text := strings.ReplaceAll(run.Stdout, "\r\n", "\n")
	before, after, skipped := strings.Cut(text, data.Get().Rules.SkippedRulesNote+"\n")
	skipped = skipped && (before == "" || strings.HasSuffix(before, "\n"))
	if skipped {
		text = before + after
	}
	if layout.hideBulkFix {
		text = withoutBulkFix(text)
	}
	formatted := formatCheckText(TerminalSafe(text), layout.columns, title, layout.maxLines)
	if formatted == "" {
		formatted = "Nothing to check.\n"
	}
	out.WriteString(StyleTerminalText(formatted, layout.color))
	return skipped
}

// isFormatCharacter is \p{Cf}.
func isFormatCharacter(character rune) bool { return unicode.Is(unicode.Cf, character) }

// UnusedDismissal is one stale `loadwise-reviewed` comment.
type UnusedDismissal struct {
	File    string
	Line    int
	RuleID  string
	Message string
}

// UnusedDismissalsText is printUnusedDismissals: a section of stale dismissal comments, one line each.
func UnusedDismissalsText(unused []UnusedDismissal, color bool) string {
	var out output
	out.line(StyleSectionHeader("Unused dismissals", color))
	for _, dismissal := range unused {
		out.safe(dismissal.File + ":" + jskit.NumberToString(float64(dismissal.Line)) + "  " + dismissal.RuleID + "  " +
			dismissal.Message)
	}
	return out.String()
}

// CombinedInput is what collectReports and runCheck assemble the structured `loadwise check` report from.
type CombinedInput struct {
	Format   string
	Selected []Checker
	Runs     []*ChildRun
	// Parsed is each checker's parsed JSON report (parsedReport), nil where there is none; unused for text.
	Parsed []*jsv.Object
	// Unreadable marks the checkers whose output could not be read.
	Unreadable map[int]bool
	// UnusedDismissals is the report's unusedDismissals array when --report-unused-dismissals was given, else nil.
	UnusedDismissals []any
}

// CombinedReport is the object `loadwise check` prints as JSON and hands to --review: each checker's report by its
// JSON key (its run for text), then unusedDismissals, then _coverage when any checker's coverage is incomplete or
// not applicable.
func CombinedReport(input CombinedInput) *jsv.Object {
	report, coverage := jsv.NewObject(), jsv.NewObject()
	for index, checker := range input.Selected {
		run := runAt(input.Runs, index)
		switch {
		case run != nil && run.NotApplicable != "":
			report.Set(checker.JSONKey, nil)
			coverage.Set(checker.JSONKey, jsv.NewObject(
				jsv.Member{Key: "status", Value: "not-applicable"}, jsv.Member{Key: "reason", Value: run.NotApplicable}))
			continue
		case run == nil:
			report.Set(checker.JSONKey, nil)
			coverage.Set(checker.JSONKey, jsv.NewObject(
				jsv.Member{Key: "status", Value: "incomplete"}, jsv.Member{Key: "reason", Value: noSourceConfigReason}))
			continue
		}
		if input.Format == "text" {
			report.Set(checker.JSONKey, jsv.NewObject(
				jsv.Member{Key: "code", Value: float64(run.Code)},
				jsv.Member{Key: "stdout", Value: run.Stdout},
				jsv.Member{Key: "stderr", Value: run.Stderr}))
		} else if index < len(input.Parsed) && input.Parsed[index] != nil {
			report.Set(checker.JSONKey, input.Parsed[index])
		} else {
			report.Set(checker.JSONKey, nil)
		}
		if input.Format != "text" && (checkerFailed(run) || input.Unreadable[index]) {
			coverage.Set(checker.JSONKey, jsv.NewObject(
				jsv.Member{Key: "status", Value: "incomplete"},
				jsv.Member{Key: "exitCode", Value: float64(max(run.Code, invalidInputCode))}))
		} else if run.ScriptsLeftOut {
			coverage.Set(checker.JSONKey, jsv.NewObject(
				jsv.Member{Key: "status", Value: "incomplete"}, jsv.Member{Key: "reason", Value: noSourceConfigReason}))
		}
	}
	if input.UnusedDismissals != nil {
		report.Set("unusedDismissals", input.UnusedDismissals)
	}
	if coverage.Len() > 0 {
		report.Set("_coverage", coverage)
	}
	return report
}

// CheckJSON is printStructuredReport's JSON branch: the combined report, indented.
func CheckJSON(report *jsv.Object, input CombinedInput) string {
	// Nesting each pretty-printed child adds two spaces per line.
	sizeHint := 0
	for index, child := range input.Parsed {
		run := runAt(input.Runs, index)
		if child != nil && run != nil {
			sizeHint += len(run.Stdout) + 2*strings.Count(run.Stdout, "\n")
		}
	}
	return jsv.IndentedLine(report, sizeHint)
}

// StructuredNotes is what runCheck writes to stderr before a structured report: each checker's notes, then a line
// for each checker whose output was unreadable or that left no result.
func StructuredNotes(input CombinedInput) string {
	var out strings.Builder
	for _, run := range input.Runs {
		if run != nil {
			out.WriteString(TerminalSafe(run.Stderr))
		}
	}
	for index, checker := range input.Selected {
		run := runAt(input.Runs, index)
		code := "undefined"
		if run != nil {
			code = jskit.NumberToString(float64(run.Code))
		}
		switch {
		case input.Unreadable[index]:
			out.WriteString(checker.Title + " checker produced unreadable output (exit " + code + ").\n")
		case checkerFailed(run) && (index >= len(input.Parsed) || input.Parsed[index] == nil):
			out.WriteString(checker.Title + " checker produced no result (exit code " + code + ").\n")
		}
	}
	return out.String()
}
