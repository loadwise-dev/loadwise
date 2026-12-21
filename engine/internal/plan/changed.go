package plan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/changes"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

const unexpectedErrorHint = "Unexpected Loadwise error. Prefix the command with --report-crashes (or set LOADWISE_CRASH_REPORTS=1) to send a crash report with Loadwise diagnostic metadata."

// ChangedScope holds the git diff state for a `--staged`, `--uncommitted`, or `--changed-since` run.
type ChangedScope struct {
	Staged      bool
	Ref         string
	Source      map[string][]changes.LineRange
	SourceErr   error
	SourceEmpty bool
	Maint       changes.Changes
	MaintErr    error
	MaintEmpty  bool
	Notices     []string
	// ContractRefErr is the stderr line emitted by `rel contracts` when the ref cannot be resolved.
	ContractRefErr string
	// ShortCircuit is true when checkrun can produce the final report immediately without scanning files.
	ShortCircuit bool
}

func prepareChangedLines(check *lwconfig.CheckOptions, hasEngine bool) (*ChangedScope, bool, error) {
	values := check.Values
	if !values.Staged && !values.Uncommitted && values.ChangedSince == nil {
		return nil, false, nil
	}
	scope := &ChangedScope{
		Staged: values.Staged,
	}
	if values.ChangedSince != nil {
		scope.Ref = *values.ChangedSince
	}
	if !hasEngine {
		// Plan-only callers without an engine still expect UnsupportedError for changed-lines.
		return nil, false, &UnsupportedError{Reason: "a changed-lines check"}
	}
	noticed := make(map[string]bool)
	hasSource := slices.ContainsFunc(check.Selected, func(name string) bool { return name != "maint" })
	hasRel := slices.Contains(check.Selected, "rel")
	hasMaint := slices.Contains(check.Selected, "maint")
	allFiles := hasSource && (len(check.Selected) > 1 || slices.Contains(check.Selected, "sec") || slices.Contains(check.Selected, "a11y"))

	if hasSource {
		source, notices, err := changes.CollectProjectChangedLines(changes.SourceChangeOptions{
			Staged:      scope.Staged,
			Ref:         scope.Ref,
			AllFiles:    allFiles,
			NoticedRefs: noticed,
		}, check.Directory, check.Cwd)
		scope.Notices = append(scope.Notices, notices...)
		if err != nil {
			scope.SourceErr = err
		} else {
			scope.Source = source
			scope.SourceEmpty = len(source) == 0
		}
	}
	if hasMaint {
		maintChanges, notices, err := changes.ReadMaintChangedRanges(check.Directory, changes.Selection{
			Staged: scope.Staged,
			Since:  scope.Ref,
		}, noticed)
		scope.Notices = append(scope.Notices, notices...)
		if err != nil {
			scope.MaintErr = err
		} else {
			scope.Maint = maintChanges
			scope.MaintEmpty = len(maintChanges.Files) == 0
		}
	}

	// If --changed-since (including --uncommitted) has changed files and rel is selected,
	// `rel contracts` must compare API contracts against the base ref — fall back to Node.
	if !scope.Staged && hasRel {
		if scope.SourceErr != nil && scope.Ref != "" {
			if isRefResolutionFailure(scope.SourceErr) {
				scope.ContractRefErr = fmt.Sprintf(
					"Cannot resolve git ref `%s` or its merge base with HEAD. In a shallow CI clone, fetch full history (`git fetch --unshallow`, or `fetch-depth: 0` in actions/checkout) and the branch you compare against.",
					scope.Ref,
				)
			} else {
				return nil, false, &UnsupportedError{Reason: "changed-since contract checks"}
			}
		} else if !scope.SourceEmpty || (hasMaint && !scope.MaintEmpty) {
			return nil, false, &UnsupportedError{Reason: "changed-since contract checks"}
		}
	}

	allEmptyOrErr := (!hasSource || scope.SourceErr != nil || scope.SourceEmpty) &&
		(!hasMaint || scope.MaintErr != nil || scope.MaintEmpty)
	if allEmptyOrErr {
		scope.ShortCircuit = true
		return scope, true, nil
	}
	return scope, false, nil
}

func isRefResolutionFailure(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not a valid object name") ||
		strings.Contains(msg, "bad revision") ||
		strings.Contains(msg, "unknown revision") ||
		strings.Contains(msg, "invalid object name") ||
		strings.Contains(msg, "bad object") ||
		strings.Contains(msg, "ambiguous argument") ||
		strings.Contains(msg, "no merge base")
}

// UnexpectedErrorHint returns the stderr hint printed by Node on unexpected CLI errors.
func UnexpectedErrorHint() string { return unexpectedErrorHint }
