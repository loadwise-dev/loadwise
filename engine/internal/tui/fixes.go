package tui

// fixes.ts, and the boundary to whatever applies fixes. The browser never writes a source file: it asks a Fixer.

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

// Result is what a finished scan or fix batch printed.
type Result struct {
	Code           int
	Stdout, Stderr string
	// Together are a check's previews of the findings that a bulk apply fixes with one edit.
	Together map[string]together
}

// Process is a started scan or fix batch.
type Process interface {
	// Wait returns once it has ended.
	Wait() Result
	// Stop asks it to end without waiting; Wait still returns.
	Stop()
}

// FixRequest is one batch of one checker's fixes, on one snapshot of the source.
type FixRequest struct {
	Checker string
	IDs     []string
	// Findings are those of the batch as the user saw them in the report.
	Findings []*jsv.Object
	// Together are the previewed shared edits of those of them that have one.
	Together map[string]together
	// SafeOnly says every finding of the selection was a safe fix, so the writer must refuse any other.
	SafeOnly bool
}

// Fixer applies fixes. Previews need no call: the report carries each fix's diff.
type Fixer interface {
	Start(FixRequest) Process
}

// ProjectOptions is what of the check's command line a fix batch repeats.
type ProjectOptions struct {
	Directory string
	Values    lwconfig.CheckValues
}

func bulkSafeTargets(s *state, current row) []*Finding {
	targets := []*Finding{}
	for _, finding := range filterFindings(s) {
		if finding.Fixed || finding.FixSafety != safetySafe {
			continue
		}
		if current.group == nil || current.group.key == findingGroupKey(s.mode, finding) {
			targets = append(targets, finding)
		}
	}
	return targets
}

// maxIDsPerBatch leaves room for workspace paths on Windows command lines.
const maxIDsPerBatch = 512

type fixBatch struct {
	checker string
	ids     []string
}

func fixBatches(targets []*Finding) []fixBatch {
	order := []string{}
	ids := map[string][]string{}
	for _, finding := range targets {
		if _, known := ids[finding.CheckerShort]; !known {
			order = append(order, finding.CheckerShort)
		}
		ids[finding.CheckerShort] = append(ids[finding.CheckerShort], finding.ID)
	}
	batches := []fixBatch{}
	for _, checker := range order {
		for batch := range slices.Chunk(ids[checker], maxIDsPerBatch) {
			batches = append(batches, fixBatch{checker: checker, ids: batch})
		}
	}
	return batches
}

// buildFixArgs are the arguments of `loadwise fix` for a batch: the check's own folder, settings and scope, so that
// the run rescans and holds every edit to what was checked.
func buildFixArgs(checkerShort string, ids []string, project ProjectOptions) []string {
	values := project.Values
	args := []string{project.Directory, "--only", checkerShort, "--id", strings.Join(ids, ","), "--json"}
	if values.Config != nil {
		args = append(args, text.OptionArguments("--config", *values.Config)...)
	}
	if values.IncludeContextual {
		args = append(args, "--include-contextual")
	}
	for _, selector := range values.Workspace {
		args = append(args, text.OptionArguments("--workspace", selector)...)
	}
	switch {
	case values.Staged:
		args = append(args, "--staged")
	case values.Uncommitted:
		args = append(args, "--uncommitted")
	case values.ChangedSince != nil:
		args = append(args, text.OptionArguments("--changed-since", *values.ChangedSince)...)
	}
	return args
}

// readFixResult reads which ids were applied. A checker can apply some and fail others. The unified command reports
// finding objects, while standalone checkers also report bare ids.
func readFixResult(stdout string, ids []string) (fixed map[string]bool, reason string) {
	fixed = map[string]bool{}
	value, err := jsv.Parse(stdout)
	if err != nil {
		return fixed, ""
	}
	report, ok := object(value)
	if !ok || jsv.Truthy(report.Get("dryRun")) {
		return fixed, ""
	}
	for _, name := range []string{"applied", "alreadyApplied"} {
		entries, _ := report.Array(name)
		for _, entry := range entries {
			if record, ok := object(entry); ok {
				entry = record.Get("id")
			}
			if id, ok := isString(entry); ok && slices.Contains(ids, id) {
				fixed[id] = true
			}
		}
	}
	failures := report.Get("failed")
	if jsv.Nullish(failures) {
		failures = report.Get("notApplied")
	}
	if list, ok := failures.([]any); ok && len(list) > 0 {
		if record, ok := object(list[0]); ok {
			reason = stringField(record, "reason")
		}
	}
	return fixed, reason
}
