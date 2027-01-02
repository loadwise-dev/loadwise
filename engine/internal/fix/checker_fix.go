package fix

// `loadwise perf|rel|maint|sec|a11y --fix`. The checker scans as it does for a report, and the fixes are then shown and
// applied one by one. checker_maint.go has the parts of maint.

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

const (
	fixScanVariable  = "LOADWISE_FIX_SCAN"
	fixScanPrefix    = `{"fixScan":`
	maintCommand     = "maint"
	secCommand       = "sec"
	a11yCommand      = "a11y"
	reviewAndTest    = "Review the changes and run your tests; rerun the check to confirm.\n"
	needsTerminal    = "--fix asks before each change; use --fix --yes without a terminal."
	unknownID        = "unknown id"
	noAutomaticFix   = "no automatic fix; this finding needs a manual change"
	failedFixesCode  = lwconfig.InvalidInputCode
	autoplayRule     = "a11y-media-autoplay"
	whitelistRule    = "nest-validation-without-whitelist"
	jsonIndent       = 2
	alreadyEarlier   = "  Already applied by an earlier fix in this run.\n"
	appliedLine      = "  Applied.\n"
	chosenFixSummary = "\nApplied %d of %d chosen fix(es)%s.\n"
)

// checkerFix is one `<checker> --fix` run after its scan.
type checkerFix struct {
	*Session
	checker string
	// only are the ids named by --only, each once.
	only                   []string
	yes, json, noFormat    bool
	noComments             bool
	findings               []*jsv.Object
	scan                   *jsv.Object
	project                string
	hasProject             bool
	historyProject         string
	history                *fixhistory.CheckerRun
	alreadyApplied, failed []any
	applied                []string
}

// RunChecker runs `loadwise <args>`, a checker's command line with --fix, and returns its exit code. A usage mistake is an
// *lwconfig.Error.
func RunChecker(session *Session, args []string) (int, error) {
	code, err := session.runChecker(args)
	var refusal fixwrite.UsageError
	if errors.As(err, &refusal) {
		return code, lwconfig.NewUsageError(err.Error())
	}
	return code, err
}

func (session *Session) runChecker(args []string) (int, error) {
	result, err := checkrun.RunStandalone(checkrun.Options{Cwd: session.Cwd, Argv: args, PackageRoot: session.PackageRoot,
		Getenv: func(name string) string {
			if name == fixScanVariable {
				return "1"
			}
			return os.Getenv(name)
		}})
	if err != nil {
		stderr, launcher := checkrun.UnexpectedFailure(err, args, os.Getenv)
		session.printError(stderr)
		launcher.Send(os.Getenv)
		return lwconfig.InvalidInputCode, nil
	}
	if !strings.HasPrefix(result.Stdout, fixScanPrefix) {
		// A command line error, a failed scan or the usage text.
		session.print(result.Stdout)
		session.printError(result.Stderr)
		result.Launcher.Send(os.Getenv)
		return result.Code, nil
	}
	session.printError(result.Stderr)
	run, err := session.newCheckerFix(args[0], result.Stdout)
	if err != nil {
		return 0, err
	}
	if err := run.requireSafe(); err != nil {
		return 0, err
	}
	code, err := run.apply()
	if skipped, _ := run.scan.Array("skippedFiles"); err == nil && len(skipped) > 0 {
		// A refused security fix exits with its own code, and so does a scan that skipped files.
		code = skippedFilesCode
	}
	return code, err
}

func (session *Session) newCheckerFix(checker, output string) (*checkerFix, error) {
	parsed, err := jsv.Parse(output)
	object, _ := parsed.(*jsv.Object)
	scan := object.Object("fixScan")
	if err != nil || scan == nil {
		return nil, errors.New("The fix scan returned no readable report.")
	}
	options := scan.Object("options")
	on := func(name string) bool { value, _ := options.Bool(name); return value }
	only, _ := options.Array("only")
	run := &checkerFix{Session: session, checker: checker, scan: scan, only: texts(only), yes: on("yes"), json: on("json"),
		noFormat: on("no-format"), noComments: on("no-comments"), alreadyApplied: []any{}, failed: []any{}, applied: []string{}}
	run.project, run.hasProject = scan.String("project")
	findings, _ := scan.Array("findings")
	for _, finding := range findings {
		if finding, ok := finding.(*jsv.Object); ok {
			run.findings = append(run.findings, finding)
		}
	}
	return run, nil
}

// requireSafe holds the terminal screens to the safe fixes they showed.
func (run *checkerFix) requireSafe() error {
	named := slices.Compact(slices.Sorted(slices.Values(run.only)))
	return requireSafe(slices.DeleteFunc(slices.Clone(run.findings), func(finding *jsv.Object) bool {
		return !slices.Contains(named, finding.Str("id"))
	}), named)
}

func (run *checkerFix) apply() (int, error) {
	if run.checker == maintCommand {
		return run.applyMaint()
	}
	if incomplete := run.scan.Str("incomplete"); incomplete != "" {
		run.printError(text.TerminalSafe("Cannot apply security fixes because "+incomplete+". No fixes applied.") + "\n")
		return failedFixesCode, nil
	}
	options := run.scan.Object("options")
	names, _ := options.Array("files")
	files := texts(names)
	absolute := make([]string, len(files))
	for index, file := range files {
		absolute[index] = fixwrite.Resolve(run.Cwd, file)
	}
	run.historyProject = fixhistory.SourceProject(run.scan.Str("directory"), absolute, run.Stderr)
	roots := files
	if run.hasProject && run.project != "" {
		roots = []string{run.project}
	} else if len(files) == 0 {
		roots = []string{"."}
	}
	if moved, _ := run.scan.Array("movedIds"); len(moved) > 0 {
		run.printError("Note: " + strings.Join(texts(moved), ", ") + " now belong to the reliability checker; fixing them anyway. Use `loadwise rel --fix --only` from now on.\n")
	}
	fixer, err := newSourceFixer(run.Cwd, roots)
	if err != nil {
		return 0, err
	}
	if len(run.only) > 0 {
		return run.applyChosen(fixer)
	}
	return run.applyAll(fixer)
}

func (run *checkerFix) withoutComments() {
	if !run.noComments {
		return
	}
	for _, finding := range run.findings {
		if generated := finding.Object("fix"); generated != nil {
			finding.Set("fix", sitefix.WithoutWhyComment(generated, finding.Str("ruleId")))
		}
	}
}

func (run *checkerFix) byID() map[string]*jsv.Object {
	findings := map[string]*jsv.Object{}
	for _, finding := range run.findings {
		if id, ok := finding.String("id"); ok {
			findings[id] = finding
		}
	}
	return findings
}

// confirm asks the terminal screens, when they run this, before the first of these fixes is applied.
func (run *checkerFix) confirm(findings []*jsv.Object) error {
	if run.Confirm == nil {
		return nil
	}
	return run.Confirm(findings)
}

func (run *checkerFix) chosen() []*jsv.Object {
	findings := run.byID()
	var chosen []*jsv.Object
	for _, id := range run.only {
		if finding := findings[id]; finding != nil && finding.Object("fix") != nil {
			chosen = append(chosen, finding)
		}
	}
	return chosen
}

func (run *checkerFix) fail(id, reason string) {
	run.failed = append(run.failed, jsv.NewObject(jsv.Member{Key: "id", Value: id}, jsv.Member{Key: "reason", Value: reason}))
}

func (run *checkerFix) printChanges(finding *jsv.Object, showsNewFile bool) {
	for _, change := range CandidateOf(finding).Changes {
		if change.Create && showsNewFile {
			run.line("  " + change.File + " (new file)")
			for _, line := range edit.SplitRows(change.After) {
				run.line("    + " + line)
			}
			continue
		}
		run.line(fmt.Sprintf("  %s:%d", change.File, change.Line))
		for _, line := range changeLines(change) {
			run.line(line)
		}
	}
	run.explain("Note", finding.Object("fix").Str("note"), "  ")
}

func position(finding *jsv.Object) string {
	column := "undefined"
	if value, ok := finding.Number("column"); ok {
		column = jskit.NumberToString(value)
	}
	return lineOf(finding) + ":" + column
}

func (run *checkerFix) printFix(finding *jsv.Object, index, total int) {
	run.printSelectedFix(finding, index, total, false)
}

func (run *checkerFix) printSelectedFix(finding *jsv.Object, index, total int, sharedTransaction bool) {
	// Live-database findings name a table instead of a source position.
	site := finding.Str("target")
	if file := finding.Str("file"); file != "" {
		site = file + ":" + position(finding)
	}
	run.line(fmt.Sprintf("\n[%d/%d] %s %s", index, total, site, text.FindingLabel(finding)))
	run.line("  " + finding.Str("message"))
	if sharedTransaction {
		run.explain("Note", finding.Object("fix").Str("note"), "  ")
		return
	}
	run.printChanges(finding, true)
}

// printRelocations shows each edit that landed away from the reported line.
func (run *checkerFix) printRelocations(relocated []edit.Relocated) {
	for _, change := range relocated {
		run.line(fmt.Sprintf("  Note: edited %s:%d instead of the reported line %d: %s", change.File, change.Line, change.ReportedLine, change.Text))
	}
}

// rewriteKey is equal for two findings that propose the same rewrite, also with the explanation above different lines.
// It is taken before any line moves.
func rewriteKey(finding *jsv.Object) string {
	generated := finding.Object("fix")
	if jsv.Truthy(generated.Get("sourceSnapshot")) || jsv.Truthy(generated.Get("comment")) {
		return jsv.MustStringify([]any{generated.Get("sourceSnapshot"), generated.Get("changes")}, 0)
	}
	if changes, _ := sitefix.WithoutWhyComment(generated, finding.Str("ruleId")).Array("changes"); len(changes) > 0 {
		return jsv.MustStringify(changes, 0)
	}
	return jsv.MustStringify(generated.Get("changes"), 0)
}

// finishRun formats what was written and records the run. Only then may a held interrupt end it.
func (run *checkerFix) finishRun(tracker *writeTracker, findings []*jsv.Object, deferred map[*jsv.Object]bool) {
	if !run.noFormat && len(run.applied) > 0 {
		root := run.historyProject
		if root == "" {
			root = run.Cwd
		}
		tracker.format(fixwrite.Resolve(run.Cwd, root), run.Node, run.warn)
	}
	if run.history != nil {
		run.history.Finish(run.alreadyApplied, run.failed, findings, deferred)
	}
}

// applyChosen applies exactly the fixes named by --only, without asking, and reports each that could not be applied.
func (run *checkerFix) applyChosen(fixer *sourceFixer) (int, error) {
	run.history = fixhistory.NewCheckerRun(run.historyProject, run.Cwd, run.checker, run.Stderr)
	run.withoutComments()
	if err := run.confirm(run.chosen()); err != nil {
		return 0, err
	}
	release := fixwrite.HoldInterrupts()
	defer release()
	findings, written := run.byID(), map[string]bool{}
	for index, id := range run.only {
		if fixwrite.Interrupted() {
			break
		}
		finding := findings[id]
		relocated, reason := run.applyNamed(fixer, finding, written)
		if run.json {
			run.settle(id, reason)
			continue
		}
		if finding != nil && finding.Object("fix") != nil {
			// Keep every selected boundary's identity, but show a shared checkout diff once.
			sharedTransaction := reason == edit.AlreadyApplied && finding.Str("ruleId") == "pg-transaction-on-pool" && written[rewriteKey(finding)]
			run.printSelectedFix(finding, index+1, len(run.only), sharedTransaction)
		}
		if reason == "" {
			run.printRelocations(relocated)
		}
		switch run.settle(id, reason) {
		case statusShared:
			run.print(alreadyEarlier)
		case statusFailed:
			run.line("  " + id + ": not applied, " + reason + ".")
		default:
			run.print(appliedLine)
		}
	}
	run.finishRun(fixer.tracker, nil, nil)
	run.printChosen()
	return run.exitCode(), nil
}

type fixStatus int

const (
	statusApplied fixStatus = iota
	statusShared
	statusFailed
)

// settle counts the outcome of a named fix. Only a change made earlier in this run counts as done; one that was in the
// file before the run is stale.
func (run *checkerFix) settle(id, reason string) fixStatus {
	switch {
	case reason == "":
		run.applied = append(run.applied, id)
		return statusApplied
	case reason == edit.AlreadyApplied && len(run.applied) > 0:
		run.alreadyApplied = append(run.alreadyApplied,
			jsv.NewObject(jsv.Member{Key: "id", Value: id}, jsv.Member{Key: "status", Value: edit.AlreadyApplied}))
		return statusShared
	}
	run.fail(id, reason)
	return statusFailed
}

func (run *checkerFix) applyNamed(fixer *sourceFixer, finding *jsv.Object, written map[string]bool) ([]edit.Relocated, string) {
	switch {
	case finding == nil:
		return nil, unknownID
	case finding.Object("fix") == nil:
		return nil, noAutomaticFix
	}
	key := rewriteKey(finding)
	if written[key] {
		return nil, edit.AlreadyApplied
	}
	relocated, err := run.applyOne(fixer.apply, fixer.tracker, finding)
	if err != nil {
		return nil, err.Error()
	}
	written[key] = true
	return relocated, ""
}

// applyOne applies one fix and records it. An error, such as a refused path, fails this fix only.
func (run *checkerFix) applyOne(apply func(*jsv.Object, *fixRecorder) ([]edit.Relocated, error), tracker *writeTracker, finding *jsv.Object) ([]edit.Relocated, error) {
	recorder := newFixRecorder(tracker, run.history)
	relocated, err := apply(finding, recorder)
	if err != nil {
		recorder.recover(finding, err)
		return nil, err
	}
	recorder.commit(finding)
	return relocated, nil
}

func (run *checkerFix) printChosen() {
	if run.json {
		report := jsv.NewObject(jsv.Member{Key: "applied", Value: jskit.AnyItems(run.applied)},
			jsv.Member{Key: "alreadyApplied", Value: run.alreadyApplied}, jsv.Member{Key: "failed", Value: run.failed})
		if skipped, _ := run.scan.Array("skippedFiles"); run.checker == secCommand && len(skipped) > 0 {
			report.Set("skippedFiles", skipped)
		}
		run.print(jsv.MustStringify(report, jsonIndent) + "\n")
		return
	}
	shared := ""
	if len(run.alreadyApplied) > 0 && run.checker != maintCommand {
		shared = fmt.Sprintf(", %d already applied by another", len(run.alreadyApplied))
	}
	run.print(fmt.Sprintf(chosenFixSummary, len(run.applied), len(run.only), shared))
	if len(run.applied) > 0 {
		run.print(reviewAndTest)
	}
}

func (run *checkerFix) exitCode() int {
	if len(run.failed) > 0 {
		return failedFixesCode
	}
	return 0
}

// askChoice is the answer about one fix.
func (run *checkerFix) askChoice(needsReview bool) (string, error) {
	asking, closePrompt := run.openPrompt()
	defer closePrompt()
	question := "  Apply this fix? [y]es / [n]o / [a]ll remaining / [q]uit: "
	if needsReview {
		question = "  Apply this review-marked fix? [y]es / [n]o / [q]uit: "
	}
	return asking.ask(question, !needsReview)
}

// fixable are the findings whose fix the run offers. An unattended run leaves out those that need individual approval, and
// a run that has something to ask needs a terminal.
func (run *checkerFix) fixable(findings []*jsv.Object) ([]*jsv.Object, error) {
	fixable := slices.DeleteFunc(slices.Clone(findings), func(finding *jsv.Object) bool {
		generated := finding.Object("fix")
		return generated == nil || run.yes && NeedsReview(generated)
	})
	if !run.yes && len(fixable) > 0 && !run.StdinTTY {
		return nil, usage(needsTerminal)
	}
	return fixable, nil
}

// reviewEach shows each fix, asks about the ones --yes or an earlier "all" does not cover and passes every approved one to
// approve. It returns true when Ctrl+C cancelled the run.
func (run *checkerFix) reviewEach(fixable []*jsv.Object, show func(finding *jsv.Object, index, total int), approve func(*jsv.Object)) (cancelled bool) {
	applyRest := run.yes
	for index, finding := range fixable {
		show(finding, index+1, len(fixable))
		if needsReview := NeedsReview(finding.Object("fix")); !applyRest || needsReview {
			choice, err := run.askChoice(needsReview)
			switch {
			case err != nil:
				return true
			case choice == "q":
				return false
			case choice == "n":
				continue
			case choice == "a":
				applyRest = true
			}
		}
		approve(finding)
	}
	return false
}

// withoutWhitelists: `sec --fix --yes` never changes a validation whitelist, since which request bodies it then rejects is
// a product decision.
func (run *checkerFix) withoutWhitelists() (applicable, withheld []*jsv.Object) {
	if run.checker != secCommand || !run.yes {
		return run.findings, nil
	}
	for _, finding := range run.findings {
		if finding.Str("ruleId") == whitelistRule {
			withheld = append(withheld, finding)
		} else {
			applicable = append(applicable, finding)
		}
	}
	if len(withheld) > 0 {
		run.print(fmt.Sprintf("%d validation whitelist finding(s) require individual review.\n", len(withheld)))
	}
	return applicable, withheld
}

func (run *checkerFix) applyAll(fixer *sourceFixer) (int, error) {
	findings, withheld := run.withoutWhitelists()
	if run.yes {
		// An unattended run leaves a doubtful finding's edit to --only or an individual approval.
		findings, _ = run.holdDoubtful(findings, run.Cwd)
	}
	run.findings = findings
	// The scan built no edit for these, so an unattended run counts them as fixes to review.
	deferred := map[*jsv.Object]bool{}
	for _, finding := range findings {
		if run.yes && run.checker == a11yCommand && finding.Object("fix") == nil && finding.Str("ruleId") == autoplayRule &&
			finding.Str("contextualReason") == checkrun.ControlledAutoplayReview {
			deferred[finding] = true
		}
	}
	run.withoutComments()
	fixable, err := run.fixable(findings)
	if err != nil {
		return 0, err
	}
	if run.yes {
		if err := run.confirm(fixable); err != nil {
			return 0, err
		}
	}
	run.history = fixhistory.NewCheckerRun(run.historyProject, run.Cwd, run.checker, run.Stderr)
	written := map[string]bool{}
	run.reviewEach(fixable, run.printFix, func(finding *jsv.Object) {
		// From the write to its record, an interrupt waits. Between two fixes it ends the run.
		release := fixwrite.HoldInterrupts()
		defer release()
		key := rewriteKey(finding)
		if written[key] {
			run.alreadyApplied = append(run.alreadyApplied, finding.Str("id"))
			run.print(alreadyEarlier)
			return
		}
		relocated, err := run.applyOne(fixer.apply, fixer.tracker, finding)
		if err != nil {
			run.fail(finding.Str("id"), err.Error())
			run.line("  Skipped: " + err.Error() + ".")
			return
		}
		written[key] = true
		run.applied = append(run.applied, finding.Str("id"))
		run.printRelocations(relocated)
		run.print(appliedLine)
	})
	release := fixwrite.HoldInterrupts()
	defer release()
	run.finishRun(fixer.tracker, slices.Concat(findings, withheld), deferred)
	run.printSummary(len(fixable), len(deferred), " by another")
	if len(run.applied) > 0 {
		run.print(reviewAndTest)
	}
	if len(run.failed) > 0 {
		run.print("Rescan the project to review the remaining fixes.\n")
	}
	return run.exitCode(), nil
}

// printSummary counts what the run did and what it left. review starts as the findings to review that have no edit.
func (run *checkerFix) printSummary(fixable, review int, sharedSuffix string) {
	if run.yes {
		for _, finding := range run.findings {
			if generated := finding.Object("fix"); generated != nil && NeedsReview(generated) {
				review++
			}
		}
	}
	manual := len(run.findings) - fixable - review
	summary := fmt.Sprintf("\nApplied %d of %d automatic fix(es)", len(run.applied), fixable)
	if count := len(run.alreadyApplied); count > 0 {
		summary += fmt.Sprintf(", %d already applied%s", count, sharedSuffix)
	}
	if count := len(run.failed); count > 0 {
		summary += fmt.Sprintf(", %d could not be applied", count)
	}
	if review > 0 {
		summary += fmt.Sprintf("; %d fix(es) require individual review", review)
	}
	if manual > 0 {
		summary += fmt.Sprintf("; %d finding(s) need a manual change", manual)
	}
	run.print(summary + ".\n")
}
