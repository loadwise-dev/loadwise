package fix

// What a fix run prints.

import (
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// outcome is a finished run.
type outcome struct {
	*Written
	manual, review, pending []*jsv.Object
	reversalID              string
	// markContext says why a lower-confidence finding is one, as `check --all-findings` does.
	markContext bool
	// findings is how many findings the run was asked for.
	findings int
}

const (
	previewFormatNote     = "Applying will also format the edited lines with the project's formatter when one is installed. Use --no-format to turn that off."
	reversalHint          = "This run cannot be undone with --reverse. Add --record-reversal to a later fix run to make it undoable."
	stagedWorkingTreeNote = "These fixes are in the working tree only. Run git add on the changed files so they are part of the commit."
)

func objects(findings []*jsv.Object) []any {
	items := make([]any, len(findings))
	for index, finding := range findings {
		items[index] = finding
	}
	return items
}

// jsonReport is the --json report.
func (o *outcome) jsonReport(c *command, instructions string) *jsv.Object {
	notApplied := []any{}
	for _, refused := range o.Refused {
		entry := jsv.NewObject()
		for _, key := range []string{"checker", "id", "ruleId"} {
			if refused.Finding.Has(key) {
				entry.Set(key, refused.Finding.Get(key))
			}
		}
		if refused.Finding.Str("file") != "" {
			entry.Set("file", refused.Finding.Get("file"))
		}
		if refused.Finding.Has("line") {
			entry.Set("line", refused.Finding.Get("line"))
		}
		entry.Set("reason", refused.Reason)
		notApplied = append(notApplied, entry)
	}
	report := jsv.NewObject(
		jsv.Member{Key: "changedFiles", Value: float64(len(o.Updates))},
		jsv.Member{Key: "dryRun", Value: c.dryRun},
		jsv.Member{Key: "applied", Value: objects(o.Applied)},
		jsv.Member{Key: "manual", Value: objects(o.manual)},
		jsv.Member{Key: "pendingReview", Value: objects(o.pending)},
		jsv.Member{Key: "notApplied", Value: notApplied},
		jsv.Member{Key: "instructions", Value: instructions},
	)
	if o.reversalID != "" {
		report.Set("reversalId", o.reversalID)
	}
	if len(o.Skipped) > 0 {
		skipped := make([]any, len(o.Skipped))
		for index, file := range o.Skipped {
			skipped[index] = file.Object()
		}
		report.Set("skippedFiles", skipped)
	}
	return report
}

func quoted(parts []string) string {
	shown := make([]string, len(parts))
	for index, part := range parts {
		shown[index] = text.QuoteArgument(part, runtime.GOOS == "windows")
	}
	return strings.Join(shown, " ")
}

func (c *command) handoffCommand() string {
	args := slices.Concat(c.selected, c.scopeArgs)
	if c.allFindings {
		args = append(args, "--all-findings")
	}
	for _, rule := range c.rules {
		args = append(args, "--rule", rule)
	}
	return strings.TrimSuffix("loadwise fix --handoff "+quoted(args), " ")
}

// instructions are the closing lines of a run.
func (c *command) instructions(o *outcome) string {
	switch {
	case c.dryRun && len(o.Updates) > 0:
		return "To apply these fixes, run:\n" + c.applyCommand
	case c.dryRun:
		return "No proposed edits to apply."
	case !fixhistory.IsAgentSession() && o.findings > 0:
		return "Review the changes and remaining findings, then run your tests."
	case !fixhistory.IsAgentSession():
		return "No findings in the selected checkers."
	case o.findings == 0:
		return "For a coding agent reviewing an earlier fix run, use its saved report or working diff to verify the applied changes against callers and tests."
	}
	lines := []string{
		"For the coding agent running this fix: reevaluate every in-scope finding, including fixes already applied and those pending review.",
		"Inspect the actual edited hunks, callers and tests. Correct a mistaken edit within the authorized scope, preserving unrelated work.",
	}
	if len(o.manual) > 0 {
		lines = append(lines, "Run `"+c.handoffCommand()+"` with the same Loadwise executable for current manual locations.")
	}
	return strings.Join(append(lines, "Explain false positives or intended behavior, and flag decisions that need input. Run the relevant tests and rescan. Respect requests limited to generated edits or review only."), "\n")
}

func location(finding *jsv.Object) string {
	return fmt.Sprintf("%s:%s  %s/%s  #%s", finding.Str("file"), lineOf(finding), finding.Str("checker"), finding.Str("ruleId"), finding.Str("id"))
}

func lineOf(finding *jsv.Object) string {
	if line, ok := finding.Number("line"); ok {
		return jskit.NumberToString(line)
	}
	return "undefined"
}

func counted(count int, noun, plural string) string {
	if count == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %s", count, plural)
}

func (session *Session) explain(label, explanation, indent string) {
	if explanation == "" {
		return
	}
	for _, line := range text.LabelledLines(label, explanation, indent) {
		session.line(line)
	}
}

func (session *Session) explainContext(finding *jsv.Object, markContext bool, indent string) {
	if markContext {
		session.explain("Lower confidence", finding.Str("contextualReason"), indent)
	}
}

var whyCommentStart = regexp.MustCompile(`^Loadwise [^:]+: `)

// ruleWhy is why a fix for the rule changed the code: its why-comment without the comment marks.
func ruleWhy(ruleID string) string {
	lines := strings.Split(sitefix.WhyComment(ruleID), "\n")
	for index, line := range lines {
		lines[index] = strings.TrimPrefix(line, "// ")
	}
	return whyCommentStart.ReplaceAllString(strings.Join(lines, " "), "")
}

func byRule(findings []*jsv.Object) [][]*jsv.Object {
	groups := jskit.NewMap[string, []*jsv.Object]()
	for _, finding := range findings {
		key := finding.Str("checker") + "\x00" + finding.Str("ruleId")
		group, _ := groups.Get(key)
		groups.Set(key, append(group, finding))
	}
	return groups.Values()
}

func (session *Session) printFixes(findings []*jsv.Object, markContext bool) {
	for _, group := range byRule(findings) {
		first, several := group[0], len(group) > 1
		title, indent := location(first), "    "
		if several {
			title, indent = fmt.Sprintf("%s/%s  (%s)", first.Str("checker"), first.Str("ruleId"), counted(len(group), "fix", "fixes")), "      "
		}
		session.line("  " + title)
		session.explain("Why", ruleWhy(first.Str("ruleId")), "    ")
		for _, finding := range group {
			if several {
				session.line(fmt.Sprintf("    %s:%s  #%s", finding.Str("file"), lineOf(finding), finding.Str("id")))
			}
			session.explain("Note", finding.Object("fix").Str("note"), indent)
			session.explainContext(finding, markContext, indent)
		}
	}
}

func (session *Session) printOutstanding(title string, findings []*jsv.Object, markContext bool) {
	if len(findings) == 0 {
		return
	}
	session.print(fmt.Sprintf("\n%s (%d)\n", title, len(findings)))
	for _, finding := range findings {
		session.line("  " + location(finding))
		session.explainContext(finding, markContext, "    ")
	}
}

func splitKeepingEnds(source string) []string {
	if source == "" {
		return nil
	}
	lines := strings.SplitAfter(source, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func patchLines(marker string, lines []string) []string {
	var shown []string
	for _, line := range lines {
		content, ended := strings.CutSuffix(line, "\n")
		if !ended {
			shown = append(shown, marker+line, `\ No newline at end of file`)
			continue
		}
		shown = append(shown, marker+strings.TrimSuffix(content, "\r"))
	}
	return shown
}

func startOf(row, count int) int {
	if count > 0 {
		return row + 1
	}
	return row
}

// previewDiff compares lines with their ends, so the preview also shows a missing final newline.
func previewDiff(before, after string) []string {
	removed, added := splitKeepingEnds(before), splitKeepingEnds(after)
	hunks, compared := edit.LineHunks(removed, added)
	if !compared {
		region := edit.ChangedRows(removed, added)
		hunks = []edit.Hunk{{Start: region.First, End: region.BeforeEnd, Rows: added[region.First:region.AfterEnd]}}
	}
	var lines []string
	offset := 0
	for _, hunk := range hunks {
		count := hunk.End - hunk.Start
		lines = append(lines, fmt.Sprintf("@@ -%d,%d +%d,%d @@", startOf(hunk.Start, count), count,
			startOf(hunk.Start+offset, len(hunk.Rows)), len(hunk.Rows)))
		lines = append(lines, patchLines("-", removed[hunk.Start:hunk.End])...)
		lines = append(lines, patchLines("+", hunk.Rows)...)
		offset += len(hunk.Rows) - count
	}
	return lines
}

func (session *Session) printDiff(updates []fixwrite.Edit, directory string) {
	session.print("\nDiff\n")
	for _, update := range updates {
		name, before := system.RelativePosix(directory, update.File), ""
		header := "--- /dev/null"
		if update.Before != nil {
			before, header = *update.Before, "--- a/"+name
		}
		for _, line := range append([]string{header, "+++ b/" + name}, previewDiff(before, *update.After)...) {
			session.print(text.StylePatchLine(text.TerminalSafe(line), session.color()) + "\n")
		}
	}
}

func (session *Session) printReport(c *command, o *outcome, instructions string) {
	includeReview := c.approval != ApprovedAutomatic || c.interactive
	verb, kind := "Applied", "automatic"
	switch {
	case c.dryRun:
		verb, kind = "Preview", "proposed"
	case includeReview:
		kind = "generated"
	}
	session.print(fmt.Sprintf("%s: %s in %s.\n", verb, counted(len(o.Applied), kind+" fix", kind+" fixes"), counted(len(o.Updates), "file", "files")))
	session.printFixes(o.Applied, o.markContext)
	if includeReview {
		reviewed := map[string]bool{}
		for _, finding := range o.review {
			reviewed[finding.Str("id")] = true
		}
		count := 0
		for _, finding := range o.Applied {
			if reviewed[finding.Str("id")] {
				count++
			}
		}
		if count > 0 {
			session.print("  Includes " + counted(count, "review-marked fix", "review-marked fixes") + ".\n")
		}
	}
	if c.dryRun && len(o.Updates) > 0 {
		session.printDiff(o.Updates, c.scope.Directory)
	}
	session.printOutstanding("Requires individual review", o.pending, o.markContext)
	if !includeReview {
		unsafe := 0
		for _, finding := range o.pending {
			if !needsSelection(finding.Object("fix")) {
				unsafe++
			}
		}
		if unsafe > 0 {
			session.print("\n" + counted(unsafe, "more fix", "more fixes") + " available with --unsafe-fixes (review each change first).\n")
		}
	}
	session.printOutstanding("Manual changes", o.manual, o.markContext)
	if len(o.Refused) > 0 {
		session.print(fmt.Sprintf("\nRefused fixes (%d)\n", len(o.Refused)))
		for _, refused := range o.Refused {
			session.line("  " + location(refused.Finding))
			session.explainContext(refused.Finding, o.markContext, "    ")
			session.explain("Reason", refused.Reason, "    ")
		}
	}
	if len(o.Skipped) > 0 {
		session.print(fmt.Sprintf("\nSkipped files (%d)\n", len(o.Skipped)))
		for _, skipped := range o.Skipped {
			session.line("  " + skipped.File)
			session.explain("Reason", skipped.Reason, "    ")
		}
	}
	if !c.dryRun || len(o.Updates) > 0 {
		session.print("\n" + text.TerminalSafe(instructions) + "\n")
	}
	if len(o.Updates) == 0 {
		return
	}
	switch {
	case c.dryRun && c.format:
		session.print("\n" + previewFormatNote + "\n")
	case !c.dryRun:
		if c.scope.Staged {
			session.print("\n" + stagedWorkingTreeNote + "\n")
		}
		if o.reversalID == "" {
			session.print("\n" + reversalHint + "\n")
			return
		}
		session.print(text.TerminalSafe("\nTo preview reversal, run:\nloadwise fix --reverse "+o.reversalID+" "+quoted([]string{c.scope.Directory})) + "\n")
	}
}
