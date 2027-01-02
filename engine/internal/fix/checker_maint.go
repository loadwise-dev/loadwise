package fix

// `loadwise maint --fix`.

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

const unavailableSelection = "Another selected id is unavailable. Rescan before applying."

func isAlreadyApplied(reason string) bool { return strings.HasSuffix(reason, edit.AlreadyApplied) }

func (run *checkerFix) applyMaint() (int, error) {
	root := run.project
	if !run.hasProject {
		root = run.Cwd
	}
	run.project = fixwrite.Resolve(run.Cwd, root)
	run.historyProject = run.project
	guard, err := run.maintGuard()
	if err != nil {
		return 0, err
	}
	fixer, err := newLineFixer(run.project)
	if err != nil {
		return 0, err
	}
	if noChangedFiles, _ := run.scan.Object("options").Bool("noChangedFiles"); len(run.only) > 0 || noChangedFiles {
		return run.applyChosenMaint(fixer, guard)
	}
	return run.applyAllMaint(fixer, guard)
}

// maintGuard keeps the edits inside --workspace, --staged and --changed-since; nil without one.
func (run *checkerFix) maintGuard() (*Guard, error) {
	options := run.scan.Object("options")
	if noChangedFiles, _ := options.Bool("noChangedFiles"); noChangedFiles {
		return nil, nil
	}
	workspaces, _ := options.Array("workspace")
	scope := Scope{Caller: run.Cwd, Directory: run.project, Workspaces: texts(workspaces)}
	scope.Staged, _ = options.Bool("staged")
	if ref, given := options.String("changed-since"); given {
		scope.Ref = &ref
	}
	return NewGuard(scope, run.warn)
}

func (run *checkerFix) printMaintFix(finding *jsv.Object, index, total int) {
	run.line(fmt.Sprintf("\n[%d/%d] %s:%s [%s]", index, total, finding.Str("file"), position(finding), finding.Str("ruleId")))
	run.line("  " + finding.Str("message"))
	run.printChanges(finding, false)
}

func (run *checkerFix) printMaintOutcome(id, reason string) {
	switch {
	case reason == "":
		run.print(appliedLine)
	case isAlreadyApplied(reason):
		run.print("  " + id + ": already applied by an earlier fix.\n")
	default:
		run.line("  " + id + ": not applied, " + reason + ".")
	}
}

// applyChosenMaint applies exactly the fixes named by --only. An id whose change an earlier id of the run already made
// counts as done.
func (run *checkerFix) applyChosenMaint(fixer *lineFixer, guard *Guard) (int, error) {
	run.history = fixhistory.NewCheckerRun(run.project, run.project, maintCommand, run.Stderr)
	run.withoutComments()
	if err := run.confirm(run.chosen()); err != nil {
		return 0, err
	}
	release := fixwrite.HoldInterrupts()
	defer release()
	findings := run.byID()
	var approved []*jsv.Object
	for index, id := range run.only {
		if fixwrite.Interrupted() {
			break
		}
		finding := findings[id]
		hasFix := finding != nil && finding.Object("fix") != nil
		if hasFix && !run.json {
			run.printMaintFix(finding, index+1, len(run.only))
		}
		if hasFix && guard != nil {
			if !slices.Contains(approved, finding) {
				approved = append(approved, finding)
			}
			continue
		}
		reason := ""
		switch {
		case finding == nil:
			reason = unknownID
		case !hasFix:
			reason = noAutomaticFix
		default:
			relocated, err := run.applyOne(fixer.apply, fixer.tracker, finding)
			if err != nil {
				reason = err.Error()
			} else if !run.json {
				run.printRelocations(relocated)
			}
		}
		switch {
		case reason == "":
			run.applied = append(run.applied, id)
		case isAlreadyApplied(reason):
			run.alreadyApplied = append(run.alreadyApplied, id)
		default:
			run.fail(id, reason)
		}
		if !run.json {
			run.printMaintOutcome(id, reason)
		}
	}
	if guard != nil {
		refused := len(run.failed)
		if refused > 0 {
			// A missing or manual id keeps the entire scoped selection from being written.
			run.failEach(approved, unavailableSelection)
		} else {
			run.applyScoped(approved, guard, true)
		}
		if !run.json {
			run.printFailures(refused)
		}
		run.noFormat = true
	}
	run.finishRun(fixer.tracker, nil, nil)
	run.printChosen()
	return run.exitCode(), nil
}

func (run *checkerFix) failEach(approved []*jsv.Object, reason string) {
	for _, finding := range approved {
		run.fail(finding.Str("id"), reason)
	}
}

func (run *checkerFix) printFailures(from int) {
	for _, failure := range run.failed[from:] {
		failure := failure.(*jsv.Object)
		run.printMaintOutcome(failure.Str("id"), failure.Str("reason"))
	}
}

// applyScoped writes the approved fixes together: the first edit alone could make another staged hunk look partially
// staged. It formats what it writes.
func (run *checkerFix) applyScoped(approved []*jsv.Object, guard *Guard, requireAll bool) {
	validate := func(updates []fixwrite.Edit) error {
		if fixwrite.Interrupted() {
			return errInterrupted
		}
		return guard.Validate(updates)
	}
	options := Options{RequireAll: requireAll, Validate: validate, Note: run.warn}
	if !run.noFormat {
		options.Format = ProjectFormatter(run.Node, run.warn)
	}
	reservations := run.findings
	if reservations == nil {
		reservations = []*jsv.Object{}
	}
	written, err := applyApproved(run.project, approved,
		Selection{Findings: approved, Reservations: reservations, ByID: true, Guard: guard}, options)
	if err != nil {
		var unrestored *fixwrite.UnrestoredError
		if run.history != nil && errors.As(err, &unrestored) {
			for _, finding := range approved {
				run.history.Plan(finding, nil)
			}
		}
		run.failEach(approved, err.Error())
		return
	}
	for _, finding := range written.Applied {
		run.applied = append(run.applied, finding.Str("id"))
		if run.history != nil {
			record := run.history.Begin()
			for _, change := range changeObjects(finding.Object("fix")) {
				record(change)
			}
			run.history.Accept(finding)
		}
	}
	for _, refused := range written.Refused {
		run.fail(refused.Finding.Str("id"), refused.Reason)
	}
}

// waitsForOthers: removals from one import or export list, each approved by itself, are combined once all are known.
func (run *checkerFix) waitsForOthers(finding *jsv.Object) bool {
	switch finding.Str("ruleId") {
	case "unused-export":
		return needsSelection(finding.Object("fix"))
	case "unused-import":
		return !run.yes
	}
	return false
}

// applyAllMaint asks about each fix, or applies every automatic one. Several fixes can touch one function; a later one
// whose lines an earlier one changed is skipped as stale and comes back, rebuilt, with the next run.
func (run *checkerFix) applyAllMaint(fixer *lineFixer, guard *Guard) (int, error) {
	if run.yes {
		run.findings, _ = run.holdDoubtful(run.findings, run.project)
	}
	run.history = fixhistory.NewCheckerRun(run.project, run.project, maintCommand, run.Stderr)
	fixable, err := run.fixable(run.findings)
	if err != nil {
		return 0, err
	}
	run.withoutComments()
	if run.yes {
		if err := run.confirm(fixable); err != nil {
			return 0, err
		}
	}
	applyOne := func(finding *jsv.Object) {
		release := fixwrite.HoldInterrupts()
		defer release()
		relocated, err := run.applyOne(fixer.apply, fixer.tracker, finding)
		switch {
		case err == nil:
			run.applied = append(run.applied, finding.Str("id"))
			run.printRelocations(relocated)
			run.print(appliedLine)
		case isAlreadyApplied(err.Error()):
			run.alreadyApplied = append(run.alreadyApplied, finding.Str("id"))
			run.print("  Already applied by an earlier fix.\n")
		default:
			run.fail(finding.Str("id"), err.Error())
			run.line("  Skipped: " + err.Error() + ".")
		}
	}
	var approved []*jsv.Object
	cancelled := run.reviewEach(fixable, run.printMaintFix, func(finding *jsv.Object) {
		if guard != nil || run.waitsForOthers(finding) {
			approved = append(approved, finding)
			return
		}
		applyOne(finding)
	})
	if cancelled {
		approved = nil
	}
	if err := combineApproved(approved); err != nil {
		return 0, err
	}
	release := fixwrite.HoldInterrupts()
	defer release()
	if guard != nil {
		run.applyScoped(approved, guard, false)
		run.printFailures(0)
		run.noFormat = true
	} else {
		for _, finding := range approved {
			if fixwrite.Interrupted() {
				break
			}
			applyOne(finding)
		}
	}
	run.finishRun(fixer.tracker, run.findings, nil)
	run.printSummary(len(fixable), 0, "")
	if len(run.applied) > 0 {
		run.print(reviewAndTest)
	}
	if len(run.failed) > 0 {
		run.print("Run the same scan again to generate fixes against the current files.\n")
	}
	return run.exitCode(), nil
}
