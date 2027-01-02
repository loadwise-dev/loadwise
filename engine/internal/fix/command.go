package fix

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/clihelp"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// skippedFilesCode is the exit code of a run that left a file alone, as the checkers use for theirs.
const skippedFilesCode = lwconfig.InvalidInputCode

// Session is one `loadwise fix` process.
type Session struct {
	Cwd, PackageRoot string
	// Node is the Node.js program that runs the project's Prettier, "" when there is none.
	Node           string
	Stdout, Stderr io.Writer
	StdoutTTY      bool
	// Stdin answers the questions of --interactive.
	Stdin    io.Reader
	StdinTTY bool
	// Confirm, when set, is asked before a run that may write. It is given the findings to apply, after the rescan and
	// the approval rules. Its error ends the run with no file changed.
	Confirm func(findings []*jsv.Object) error
	// BeforeWrite, when set, is asked right before the first write, after the checks that take time. Its error ends
	// the run with no file changed.
	BeforeWrite func() error
	// answers are the lines of Stdin, once a question was asked.
	answers <-chan string
}

func (session *Session) print(output string)      { _, _ = io.WriteString(session.Stdout, output) }
func (session *Session) printError(output string) { _, _ = io.WriteString(session.Stderr, output) }

// warn prints a note on standard error.
func (session *Session) warn(note string) { session.printError(system.StderrSafe(note) + "\n") }

func (session *Session) color() bool { return checkrun.SupportsColor(session.StdoutTTY) }

// line prints scanned content as text output does.
func (session *Session) line(content string) {
	session.print(text.StyleTerminalLine(text.TerminalSafe(content), session.color()) + "\n")
}

// Run runs `loadwise fix <args>` and returns its exit code. A usage mistake is an *lwconfig.Error.
func Run(session *Session, args []string) (int, error) {
	code, err := session.run(args)
	var refusal fixwrite.UsageError
	var historyRefusal fixhistory.UsageError
	if errors.As(err, &refusal) || errors.As(err, &historyRefusal) {
		return code, lwconfig.NewUsageError(err.Error())
	}
	return code, err
}

func (session *Session) run(args []string) (int, error) {
	parsed, err := lwconfig.ParseArgs(args, commandOptions)
	if err != nil {
		return 0, lwconfig.NameUnknownOption(err, "fix", clihelp.Text("fix"))
	}
	v := values{parsed}
	switch {
	case v.on("help"):
		session.print(clihelp.Text("fix") + "\n")
		return 0, nil
	case v.on("interactive"):
		if err := session.validateInteractive(v); err != nil {
			return 0, err
		}
	case v.given("reverse"):
		return 0, session.reverse(v, v.Strings["reverse"])
	}
	c, err := newCommand(args, v, session.Cwd, session.StdoutTTY)
	if err != nil {
		return 0, err
	}
	c.args = args
	scanned, contextual, err := session.scanFindings(c)
	if err != nil {
		return 0, err
	}
	if c.pythonPreviewHash != "" {
		selected, err := c.selectedOf(scanned)
		if err != nil {
			return 0, err
		}
		return 0, session.pythonPreview(selected[0], c)
	}
	if c.handoff {
		selected, err := c.selectedOf(scanned)
		if err != nil {
			return 0, err
		}
		session.print(text.TerminalSafe(c.handoffText(selected)) + "\n")
		return 0, nil
	}
	selection, err := session.selection(c, scanned)
	if err != nil {
		return 0, err
	}
	return session.fix(c, selection, contextual)
}

// selection settles which findings the run works on and which edits keep their lines from it.
func (session *Session) selection(c *command, scanned []*jsv.Object) (Selection, error) {
	directory := c.scope.Directory
	prepared, err := c.selectedOf(scanned)
	if err != nil {
		return Selection{}, err
	}
	switch c.recipe {
	case "":
	case privateTypesRecipe:
		prepared, err = session.attachPrivateTypes(prepared, directory)
	default:
		prepared, err = session.attachRecipe(prepared, c.recipe, directory)
	}
	if err != nil {
		return Selection{}, err
	}
	for _, finding := range prepared {
		generated := finding.Object("fix")
		if generated == nil && c.ids != nil {
			return Selection{}, fmt.Errorf("Invalid --id: #%s has no generated fix.", finding.Str("id"))
		}
		if generated != nil && !c.comments {
			// Named approvals are matched to the scan by finding, so the finding itself is changed.
			finding.Set("fix", sitefix.WithoutWhyComment(generated, finding.Str("ruleId")))
		}
	}
	if err := requireSafe(prepared, c.ids); err != nil {
		return Selection{}, err
	}
	guard, err := NewGuard(c.scope, session.warn)
	if err != nil {
		return Selection{}, err
	}
	selection := Selection{Findings: prepared, ByID: c.ids != nil, Guard: guard}
	if c.ids == nil && c.rules == nil {
		selection.Findings, selection.Held = session.holdDoubtful(prepared, directory)
		return selection, nil
	}
	// Named ids are explicit, so only a bulk selection holds doubtful findings back. The review edits of the whole scan
	// keep their lines also when the selected fixes are approved.
	if c.ids == nil {
		selection.Findings, _ = session.holdDoubtful(prepared, directory)
	}
	selection.Reservations, selection.Held = session.holdDoubtful(scanned, directory)
	if selection.Reservations == nil {
		selection.Reservations = []*jsv.Object{}
	}
	return selection, nil
}

func (session *Session) fix(c *command, selection Selection, contextual bool) (int, error) {
	directory := c.scope.Directory
	classified, err := Classify(directory, selection)
	if err != nil {
		return 0, err
	}
	requireAll := c.ids != nil || c.recordReversal
	approved, pending := classified.Approved(c.approval)
	if requireAll && len(classified.OutsideScope) > 0 {
		err := usage(classified.outsideReasons())
		if c.json {
			report := outcome{Written: refusedSelection(classified.OutsideScope, Candidates(approved)), manual: classified.Manual, pending: pending}
			session.print(jsv.MustStringify(report.jsonReport(c, err.Error()), 0) + "\n")
		}
		return 0, err
	}
	approval := c.approval
	if c.interactive {
		// Every fix that is applied was seen and chosen.
		approval = ApprovedEach
		if approved, pending, err = session.approveInteractively(classified, contextual); err != nil {
			return 0, err
		}
	}
	o := &outcome{manual: classified.Manual, review: classified.Review, pending: pending, markContext: contextual,
		findings: len(selection.Findings)}
	if session.Confirm != nil && !c.dryRun {
		if err := session.Confirm(approved); err != nil {
			return 0, err
		}
	}
	var format Formatter
	if c.format {
		format = ProjectFormatter(session.Node, session.warn)
	}
	release := func() {}
	defer func() { release() }()
	o.Written, err = Apply(approved, Options{
		Directory: directory, DryRun: c.dryRun, Approval: approval, VerifyTypes: c.verifyTypes, RequireAll: requireAll,
		Format: format, Validate: selection.Guard.Validate, Note: session.warn,
		Commit: func(applied []*jsv.Object, updates []fixwrite.Edit, beforeWrite func() error) error {
			if session.BeforeWrite != nil {
				if err := session.BeforeWrite(); err != nil {
					return err
				}
			}
			// From the first write to the end of the report, an interrupt waits.
			release = fixwrite.HoldInterrupts()
			if !c.recordReversal {
				return fixwrite.WriteBatch(updates, fixwrite.BatchHooks{BeforeWrite: beforeWrite})
			}
			o.reversalID, err = session.commitReversible(directory,
				fixhistory.BulkResult{Applied: applied, Manual: o.manual, PendingReview: o.pending}, updates, beforeWrite)
			return err
		},
	})
	if err != nil {
		if c.ids != nil && c.json && o.Written == nil {
			// A staged hunk can combine several findings. Report the batch failure without blaming a particular ID.
			if refusal, ok := errors.AsType[*edit.Refused](err); ok {
				o.Written = &Written{Refused: batchRefusals(approved, refusal.Reason)}
			}
		}
		if requireAll && c.json && o.Written != nil && len(o.Refused) > 0 {
			session.print(jsv.MustStringify(o.jsonReport(c, err.Error()), 0) + "\n")
			if len(o.Skipped) > 0 {
				return skippedFilesCode, nil
			}
		}
		return 0, err
	}
	o.Refused = append(classified.OutsideScope, o.Refused...)
	return session.output(c, o)
}

// commitReversible saves the evidence that undoes the run before the first file changes.
func (session *Session) commitReversible(directory string, result fixhistory.BulkResult, updates []fixwrite.Edit, beforeWrite func() error) (string, error) {
	recorded := make([]fixhistory.FileUpdate, len(updates))
	for index, update := range updates {
		recorded[index] = fixhistory.FileUpdate{File: update.File, Before: update.Before, After: *update.After}
	}
	id, err := fixhistory.RecordBulk(directory, result, recorded, func(runID string) error {
		receipt, err := fixhistory.ReadReversal(directory, runID)
		if err != nil {
			return err
		}
		return fixwrite.WriteBatch(updates, fixwrite.BatchHooks{
			BeforeWrite: beforeWrite,
			OnCommit:    func() error { return receipt.SetState("applied") },
			OnRestored:  receipt.Discard,
		})
	}, session.Stderr)
	if err == nil && id == "" {
		err = errors.New("Could not save reversible fix history.")
	}
	return id, err
}

func (session *Session) output(c *command, o *outcome) (int, error) {
	if c.patch {
		return session.outputPatch(c, o)
	}
	if len(o.Updates) > 0 && !c.dryRun && !c.recordReversal {
		if _, err := fixhistory.RecordBulk(c.scope.Directory,
			fixhistory.BulkResult{Applied: o.Applied, Manual: o.manual, PendingReview: o.pending}, nil, nil, session.Stderr); err != nil {
			return 0, err
		}
	}
	code := exitCode(o)
	instructions := c.instructions(o)
	if c.requestReview && !c.dryRun {
		session.printError(checkrun.ReviewFix(checkrun.Options{Cwd: session.Cwd, Argv: c.args, Getenv: os.Getenv, PackageRoot: session.PackageRoot},
			c.scope.Directory, o.jsonReport(c, instructions)))
	}
	if c.json {
		session.print(jsv.MustStringify(o.jsonReport(c, instructions), 0) + "\n")
		return code, nil
	}
	session.printReport(c, o, instructions)
	return code, nil
}

// outputPatch prints only the patch on standard output, so it can be piped; what it leaves out goes to standard error.
func (session *Session) outputPatch(c *command, o *outcome) (int, error) {
	for _, refused := range o.Refused {
		session.printError(text.TerminalSafe(location(refused.Finding)+": "+refused.Reason) + "\n")
	}
	for _, skipped := range o.Skipped {
		session.printError(text.TerminalSafe(skipped.File+": "+skipped.Reason) + "\n")
	}
	patch, err := Patch(o.Updates, c.scope.Directory)
	if err != nil {
		return 0, err
	}
	session.print(patch)
	return exitCode(o), nil
}

func exitCode(o *outcome) int {
	if len(o.Skipped) > 0 {
		return skippedFilesCode
	}
	return 0
}

// NewSession is a session over the process's own streams.
func NewSession(cwd, packageRoot, node string) *Session {
	return &Session{Cwd: cwd, PackageRoot: packageRoot, Node: node, Stdin: os.Stdin, StdinTTY: system.IsTerminal(os.Stdin), Stdout: os.Stdout, Stderr: os.Stderr, StdoutTTY: system.IsTerminal(os.Stdout)}
}
