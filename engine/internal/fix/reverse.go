package fix

// `loadwise fix --reverse <run id>`: undoes the edits of a recorded run.

import (
	"fmt"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

var reverseOptions = map[string]bool{"reverse": true, "dry-run": true, "apply": true, "json": true}

func (session *Session) reverse(v values, runID string) error {
	allowed := len(v.Positionals) <= 1
	for name := range v.Booleans {
		allowed = allowed && reverseOptions[name]
	}
	for name := range v.Strings {
		allowed = allowed && reverseOptions[name]
	}
	for name := range v.Multiples {
		allowed = allowed && reverseOptions[name]
	}
	if !allowed {
		return usage("--reverse accepts only one project directory and the --dry-run, --apply, and --json options.")
	}
	if v.on("apply") && v.on("dry-run") {
		return usage("Choose either --dry-run or --apply with --reverse.")
	}
	directory := "."
	if len(v.Positionals) == 1 {
		directory = v.Positionals[0]
	}
	root, err := fixwrite.RealTarget(fixwrite.Resolve(session.Cwd, directory))
	if err != nil {
		return err
	}
	if !v.on("apply") {
		return session.reverseRun(root, runID, false, v.on("json"))
	}
	// The receipt says how far a reversal got, so an interrupt waits until it and the files agree.
	defer fixwrite.HoldInterrupts()()
	return fixhistory.WithReversalLock(root, runID, func() error { return session.reverseRun(root, runID, true, v.on("json")) })
}

func (session *Session) reverseRun(root, runID string, apply, asJSON bool) error {
	receipt, err := fixhistory.ReadReversal(root, runID)
	if err != nil {
		return err
	}
	state := receipt.State
	updates, err := fixhistory.UndoEdits(root, receipt.Proof, state == "applying" || state == "reversing")
	if err != nil {
		return err
	}
	if apply {
		if state == "" {
			state = "applied"
		}
		if err := receipt.SetState("reversing"); err != nil {
			return err
		}
		if err := fixwrite.WriteBatch(updates, fixwrite.BatchHooks{
			OnCommit:   func() error { return receipt.SetState("reversed") },
			OnRestored: func() error { return receipt.SetState(state) },
		}); err != nil {
			return err
		}
	}
	patch := ""
	if !apply {
		if patch, err = Patch(updates, root); err != nil {
			return err
		}
	}
	switch {
	case asJSON:
		session.print(jsv.MustStringify(reverseReport(root, runID, updates, apply, patch), 0) + "\n")
	case apply:
		session.print(fmt.Sprintf("Reversed fix run %s in %d file(s).\n", runID, len(updates)))
	default:
		session.print("Reversal preview for fix run " + runID + ". Review the patch, then rerun with --apply to reverse it.\n\n" + text.TerminalSafe(patch))
	}
	return nil
}

func reverseReport(root, runID string, updates []fixwrite.Edit, applied bool, patch string) *jsv.Object {
	files := make([]any, len(updates))
	for index, update := range updates {
		action := "restore"
		if update.After == nil {
			action = "remove"
		}
		files[index] = jsv.NewObject(jsv.Member{Key: "file", Value: system.RelativePosix(root, update.File)}, jsv.Member{Key: "action", Value: action})
	}
	report := jsv.NewObject(jsv.Member{Key: "runId", Value: runID}, jsv.Member{Key: "dryRun", Value: !applied}, jsv.Member{Key: "files", Value: files})
	if !applied {
		report.Set("patch", patch)
	}
	return report
}
