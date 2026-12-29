package checkrun

import (
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const (
	invalidInputCode  = 2
	thresholdMetCode  = 1
	noFrontendSources = "no-frontend-sources"
	// noSupportedSources is a project without a file maintainability reads.
	noSupportedSources = "no-supported-sources"
)

// checkerKeys are reportNames of checker-names.ts: each checker's JSON key.
var checkerKeys = map[string]string{
	"perf":  "performance",
	"rel":   "reliability",
	"maint": "maintainability",
	"sec":   "security",
	"a11y":  "accessibility",
}

// notApplicableRun is the run of a checker that does not apply to the project (runAccessibilityChecker's
// no-frontend-sources run).
func (c *Context) notApplicableRun(pillar, reason string) (*text.ChildRun, error) {
	if pillar != "a11y" || reason != noFrontendSources {
		return nil, internalFailure(pillar, "no not-applicable run for %q", reason)
	}
	note := "Note: no frontend sources (JSX, HTML, Vue, Svelte or Angular templates) in " + c.Plan.Check.Directory +
		"; skipped the accessibility checker."
	return &text.ChildRun{Stderr: note + "\n", NotApplicable: reason}, nil
}

// checkOutput is runCheck of lib/shared/check.ts from the checkers' runs to what check prints and its exit status,
// with the agent review prompt bin/loadwise.ts adds after it.
func (c *Context) checkOutput(runs []*text.ChildRun, dismissals *dismissalReport) (*Result, error) {
	check := c.Plan.Check
	runs = dedupeCompilerNotes(dedupeBrokenConfigNotes(dedupeMissingBaseNotes(runs)))
	selected := checkers(check.Selected)
	var notes strings.Builder
	writeNotes(&notes, c.Plan.Notes, runs)
	if dismissals != nil {
		notes.WriteString(dismissals.stderr)
	}
	result := &Result{}
	if check.Format == "text" {
		options, err := c.textOptions(check, selected)
		if err != nil {
			return nil, err
		}
		result.Code = withDismissalCode(combinedExitCode(runs, false), dismissals)
		if err := c.fixFacts(&options, runs, result.Code); err != nil {
			return nil, err
		}
		c.unconfiguredFacts(&options, runs)
		stdout, stderr := text.CheckText(options, runs, result.Code)
		result.Stdout = text.ScanScope(options, "") + stdout
		if dismissals != nil && len(dismissals.unused) > 0 {
			result.Stdout += "\n" + text.UnusedDismissalsText(dismissals.lines(), c.supportsColor())
		}
		result.Stdout = c.reportText(result.Stdout)
		notes.WriteString(stderr)
	} else {
		stdout, code, err := c.structuredReport(check, selected, runs, &notes, dismissals)
		if err != nil {
			return nil, err
		}
		result.Stdout, result.Code = stdout, code
		if check.Values.Open && check.Format == "html" {
			file, openErr := writeAndOpenHTMLReport(stdout)
			if file != "" {
				result.Stdout = "Opened HTML report: " + file + "\n"
			}
			if openErr != nil {
				if file != "" {
					notes.WriteString("Note: saved HTML report to " + file + " but could not open browser: " + openErr.Error() + "\n")
					result.Stdout = "Saved HTML report: " + file + "\n"
				} else {
					notes.WriteString("Note: could not write HTML report: " + openErr.Error() + "\n")
				}
			}
		}
		if check.Values.Review {
			notes.WriteString(c.reviewHandoff(c.report, code, reviewNotes(selected, runs)))
		}
	}
	if c.promptsReview() {
		notes.WriteString(reviewPrompt + "\n")
	}
	result.Stderr = notes.String()
	if slices.ContainsFunc(runs, func(run *text.ChildRun) bool { return run != nil && run.NotApplicable == "" }) {
		c.notifyEditor(check.Directory)
	}
	if c.offersEditorSetup() {
		result.Launcher.EditorHint = &EditorHint{Directory: check.Directory,
			ShowSetup: check.Format == "text" && result.Code != invalidInputCode}
	}
	result.Launcher.CrashReport = c.crashed.Load()
	return result, nil
}

// Apply after layout so line wrapping cannot introduce new workflow delimiters.
func (c *Context) reportText(stdout string) string {
	if c.Getenv("GITHUB_ACTIONS") == "true" {
		return system.EscapeWorkflowCommands(stdout)
	}
	return stdout
}

func reviewNotes(selected []text.Checker, runs []*text.ChildRun) []reviewNote {
	notes := make([]reviewNote, len(selected))
	for index, checker := range selected {
		notes[index].pillar = checker.JSONKey
		if index < len(runs) && runs[index] != nil {
			notes[index].stderr = runs[index].Stderr
		}
	}
	return notes
}

// writeNotes writes check's own notes, without those a checker's run already carries.
func writeNotes(out *strings.Builder, notes []string, runs []*text.ChildRun) {
	emittedByRuns := map[string]bool{}
	for _, run := range runs {
		if run == nil || run.Stderr == "" {
			continue
		}
		for _, line := range strings.Split(strings.TrimSuffix(run.Stderr, "\n"), "\n") {
			if run.NotApplicable == noFrontendSources || files.IsSkippedNote(line) {
				emittedByRuns[line] = true
			}
		}
	}
	for _, note := range notes {
		if emittedByRuns[note] {
			continue
		}
		emittedByRuns[note] = files.IsSkippedNote(note)
		out.WriteString(note + "\n")
	}
}

// writeSkippedNotes writes the runs' notes about files and folders left out, each once.
func writeSkippedNotes(out *strings.Builder, runs []*text.ChildRun) {
	written := map[string]bool{}
	for _, run := range runs {
		if run == nil {
			continue
		}
		for line := range strings.Lines(run.Stderr) {
			if files.IsSkippedNote(strings.TrimSuffix(line, "\n")) && !alreadyReported(line, written) {
				out.WriteString(line)
			}
		}
	}
}

func checkers(names []string) []text.Checker {
	selected := make([]text.Checker, len(names))
	for index, name := range names {
		key := checkerKeys[name]
		selected[index] = text.Checker{Name: name, Title: strings.ToUpper(key[:1]) + key[1:], JSONKey: key}
	}
	return selected
}

// textOptions are the parsed options printCheckTextReport reads, without the facts only fixFacts settles.
func (c *Context) textOptions(check *lwconfig.CheckOptions, selected []text.Checker) (text.CheckOptions, error) {
	projectPath, err := c.projectPath(check.Directory)
	if err != nil {
		return text.CheckOptions{}, err
	}
	values := check.Values
	return text.CheckOptions{
		ProjectPath: projectPath,
		Selected:    selected,
		Values: text.CheckValues{
			Staged:            values.Staged,
			Uncommitted:       values.Uncommitted,
			ChangedSince:      values.ChangedSince,
			Workspace:         values.Workspace,
			Config:            values.Config,
			Online:            values.Online,
			IncludeContextual: values.IncludeContextual,
			MinImpact:         values.MinImpact,
			Ignore:            values.Ignore,
			Only:              values.Only,
			Skip:              values.Skip,
		},
		BaselineRead:     check.Baseline.Baseline != nil,
		BaselineWrite:    check.Baseline.WriteBaseline != nil,
		Columns:          c.Options.StdoutColumns,
		Color:            c.supportsColor(),
		Verbose:          values.Verbose,
		Windows:          runtime.GOOS == "windows",
		HasProjectConfig: projectConfig(check.Directory) != "",
	}, nil
}

// combinedExitCode is combinedExitCode of check.ts: 2 when a checker failed or its output was unreadable, else 1
// when one met its threshold.
func combinedExitCode(runs []*text.ChildRun, failed bool) int {
	met := false
	for _, run := range runs {
		if run == nil {
			continue
		}
		if run.Code != 0 && run.Code != thresholdMetCode {
			failed = true
		}
		met = met || run.Code == thresholdMetCode
	}
	switch {
	case failed:
		return invalidInputCode
	case met:
		return thresholdMetCode
	}
	return 0
}

// structuredReport is runCheck's branch for the structured formats: it writes the checkers' notes to notes and
// returns the report printStructuredReport prints, with the exit status.
func (c *Context) structuredReport(check *lwconfig.CheckOptions, selected []text.Checker, runs []*text.ChildRun,
	notes *strings.Builder, dismissals *dismissalReport) (string, int, error) {
	input := text.CombinedInput{Format: check.Format, Selected: selected, Runs: runs, Unreadable: map[int]bool{}}
	for index := range selected {
		var run *text.ChildRun
		if index < len(runs) {
			run = runs[index]
		}
		report, unreadable := parsedReport(run)
		// A successful baseline write sends its confirmation to stderr instead of printing a report.
		if check.Baseline.WriteBaseline != nil && run != nil && run.Code == 0 && jskit.Trim(run.Stdout) == "" {
			report, unreadable = nil, false
		}
		if check.Values.Confidence && report != nil {
			findings, _ := report.Array("findings")
			for _, finding := range findings {
				explainFinding(finding.(*jsv.Object))
			}
		}
		input.Parsed = append(input.Parsed, report)
		if unreadable {
			input.Unreadable[index] = true
		}
	}
	code := withDismissalCode(combinedExitCode(runs, len(input.Unreadable) > 0), dismissals)
	if dismissals != nil {
		input.UnusedDismissals = dismissals.values()
		if len(dismissals.unused) > 0 && check.Format != "json" {
			notes.WriteString(text.UnusedDismissalsText(dismissals.lines(), c.supportsColor()))
		}
	}
	report := text.CombinedReport(input)
	c.report = report
	notes.WriteString(text.StructuredNotes(input))
	if check.Format == "json" {
		return text.CheckJSON(report), code, nil
	}
	output, err := c.renderReport(check, selected, input.Parsed, report.Object("_coverage"))
	if err != nil {
		return "", 0, &abortedCheck{stderr: notes.String() + failureLines(err.Error())}
	}
	if output != "" {
		output += "\n"
	}
	return output, code, nil
}

// parsedReport is parsedReport of check.ts before --confidence: the checker's JSON report, nil when it has none,
// and whether its output was unreadable.
func parsedReport(run *text.ChildRun) (*jsv.Object, bool) {
	if run == nil || run.NotApplicable != "" || (run.Code != 0 && run.Code != thresholdMetCode && run.Code != invalidInputCode) {
		return nil, false
	}
	parsed, err := jsv.Parse(run.Stdout)
	report, _ := parsed.(*jsv.Object)
	var findings []any
	readable := err == nil && report != nil
	if readable {
		findings, readable = report.Get("findings").([]any)
	}
	for _, finding := range findings {
		object, isObject := finding.(*jsv.Object)
		if !readable || !isObject {
			readable = false
			break
		}
		_, hasRule := object.Get("ruleId").(string)
		_, hasMessage := object.Get("message").(string)
		readable = hasRule && hasMessage
	}
	if !readable {
		return nil, run.Code != invalidInputCode
	}
	return report, false
}

// reviewPrompt is what promptReview of lib/shared/agent/agent-session.ts prints in an agent session.
const reviewPrompt = "Loadwise agent review: From the checked project, run `loadwise agent instructions` with this same CLI and follow the workflow now. Review every in-scope finding and earlier fix against the code, callers and tests. Keep check-only requests read-only. Tell the user which changes you recommend and why, flag false positives and skipped coverage, and let the user choose what to change. Use scoped `loadwise agent history` and `loadwise agent verify` to account for each outcome."

// promptsReview is promptReview's condition for the check's command line.
func (c *Context) promptsReview() bool {
	if !c.isAgentSession() {
		return false
	}
	args := c.Options.Argv
	if len(args) > 0 && args[0] == "--report-crashes" {
		args = args[1:]
	}
	command, subcommand := "", ""
	if len(args) > 0 {
		command = args[0]
	}
	if len(args) > 1 {
		subcommand = args[1]
	}
	if slices.Contains([]string{"agent", "explain", "report-fp", "lsp", "editor", "completion", "--version", "-v"}, command) {
		return false
	}
	if (command == "perf" || command == "maint") && subcommand == "agent" {
		return false
	}
	if end := slices.Index(args, "--"); end != -1 {
		args = args[:end]
	}
	return !slices.ContainsFunc(args, func(arg string) bool { return arg == "--help" || arg == "-h" || arg == "--watch" })
}

var agentOptOut = map[string]bool{"0": true, "false": true, "no": true, "off": true, "none": true, "disabled": true}

// isAgentSession is isAgentSession of lib/shared/agent/agent-session.ts.
func (c *Context) isAgentSession() bool {
	if value, set := c.lookupEnv("LOADWISE_AGENT"); set {
		return value == "1"
	}
	if agent := jskit.Trim(c.Getenv("AI_AGENT")); agent != "" && !agentOptOut[asciiLower(agent)] {
		return true
	}
	if jskit.Trim(c.Getenv("CODEX_TOOL_CALL_ID")) != "" && jskit.Trim(c.Getenv("CODEX_THREAD_ID")) != "" {
		return true
	}
	for _, name := range []string{"CLAUDE_CODE_CHILD_SESSION", "CLAUDECODE", "CURSOR_AGENT", "WINDSURF_AGENT",
		"CLINE_ACTIVE", "ROO_CODE", "AIDER", "GEMINI_CLI", "COPILOT_AGENT"} {
		if c.Getenv(name) == "1" {
			return true
		}
	}
	return false
}

// supportsColor is supportsColor of lib/shared/system/terminal-style.ts for stdout.
func (c *Context) supportsColor() bool {
	if c.Getenv("NO_COLOR") != "" || c.Getenv("TERM") == "dumb" {
		return false
	}
	if forced, set := c.lookupEnv("FORCE_COLOR"); set {
		return forced != "0" && jskit.ToLowerCase(forced) != "false"
	}
	return !c.isAgentSession() && c.Options.StdoutTTY
}

// offersEditorSetup is shouldOfferEditorSetup of check.ts.
func (c *Context) offersEditorSetup() bool {
	return c.Options.StdoutTTY && c.Options.StderrTTY && c.Getenv("CI") == "" && !c.isAgentSession() &&
		c.Getenv("LOADWISE_EDITOR_SCAN") != "1" && c.Getenv("LOADWISE_SKIP_EDITOR_REFRESH") != "1"
}
