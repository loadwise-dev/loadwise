package plan

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/changes"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/contracts"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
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
	// Contracts is the `rel contracts` comparison of a --changed-since run, which joins the reliability report.
	Contracts *contracts.Report
	// ContractErr is why the contracts could not be compared.
	ContractErr error
	// ShortCircuit is true when checkrun can produce the final report immediately without scanning files.
	ShortCircuit bool
}

// skipsMaint is true when the change leaves maintainability nothing to scan, or cannot be read.
func (scope *ChangedScope) skipsMaint() bool {
	return scope != nil && (scope.MaintErr != nil || scope.MaintEmpty)
}

// skipsSource is true when the change has no file the source checkers of the commands read.
func (scope *ChangedScope) skipsSource(check *lwconfig.CheckOptions, commands []string) bool {
	return scope != nil && scope.Source != nil && scope.SourceEmpty && !looksUpDependencies(check, commands)
}

// looksUpDependencies is true when security runs under --online: lockfile advisories do not depend on the changed lines.
func looksUpDependencies(check *lwconfig.CheckOptions, commands []string) bool {
	return check.Values.Online && slices.Contains(commands, "sec")
}

func hasProjectConfig(directory string) bool {
	return slices.ContainsFunc([]string{"tsconfig.json", "jsconfig.json"}, func(name string) bool {
		info, err := observed.Stat(filepath.Join(directory, name))
		return err == nil && !info.IsDir()
	})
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
		// Only a plan that sends nothing has no engine, and a change cannot be planned without one.
		return nil, false, &Error{Message: "A changed-lines check cannot be planned without the engine.", ExitCode: invalidInputCode}
	}
	noticed := make(map[string]bool)
	hasMaint := slices.Contains(check.Selected, "maint")
	// A shared source child, security and accessibility read more than source files.
	sourceCheckers := slices.DeleteFunc(slices.Clone(check.Selected), func(name string) bool { return name == "maint" })
	allFiles := len(sourceCheckers) > 1 || slices.Contains(sourceCheckers, "sec") || slices.Contains(sourceCheckers, "a11y")
	hasSource := len(sourceCheckers) > 0
	hasRel := slices.Contains(check.Selected, "rel")

	// The source scan names its files by their real paths, so a folder given through a link has its changed files
	// collected under the folder it leads to.
	sourceDirectory := check.Directory
	if physical, err := nativeRealpath(sourceDirectory); err == nil {
		sourceDirectory = physical
	}
	if hasSource {
		source, notices, err := changes.CollectProjectChangedLines(changes.SourceChangeOptions{
			Staged:      scope.Staged,
			Ref:         scope.Ref,
			AllFiles:    allFiles,
			NoticedRefs: noticed,
		}, sourceDirectory, check.Cwd)
		scope.Notices = append(scope.Notices, notices...)
		if err != nil {
			scope.SourceErr = err
		} else {
			scope.Source = source
			scope.SourceEmpty = len(source) == 0
			check.IsChangedFile = func(file string) bool {
				_, changed := source[system.FileKey(file)]
				return changed
			}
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
		check.ChangedMaintFiles = append([]string{}, scope.Maint.Files...)
	}

	// With --changed-since (including --uncommitted), `rel contracts` compares API contracts against the base ref.
	if !scope.Staged && hasRel && scope.Ref != "" {
		if scope.SourceErr != nil {
			if isRefResolutionFailure(scope.SourceErr) {
				scope.ContractRefErr = fmt.Sprintf(
					"Cannot resolve git ref `%s` or its merge base with HEAD. In a shallow CI clone, fetch full history (`git fetch --unshallow`, or `fetch-depth: 0` in actions/checkout) and the branch you compare against.",
					scope.Ref,
				)
			} else {
				scope.compareContracts(check)
			}
		} else {
			scope.compareContracts(check)
		}
	}

	allEmptyOrErr := (!hasSource || scope.SourceErr != nil || scope.SourceEmpty) && (!hasMaint || scope.skipsMaint())
	// A checker says when the folder has no source it could check, which only the full plan finds out: always for
	// accessibility (no frontend sources), and for the others in a folder without its own config.
	needsPlan := hasSource && scope.SourceErr == nil && scope.MaintErr == nil &&
		(slices.Contains(check.Selected, "a11y") || !hasProjectConfig(check.Directory))
	if allEmptyOrErr && !needsPlan && !(scope.SourceErr == nil && looksUpDependencies(check, check.Selected)) {
		scope.ShortCircuit = true
		return scope, true, nil
	}
	return scope, false, nil
}

// compareContracts records the comparison, or why it failed: then the reliability checker failed, not the check.
func (scope *ChangedScope) compareContracts(check *lwconfig.CheckOptions) {
	includes, err := ContractScope(check.Cwd, check.Directory, check.Values.Workspace, func(file string) bool {
		return check.Settings != nil && check.Settings.IsIgnored(check.Directory, file, false)
	})
	if err == nil {
		scope.Contracts, err = contracts.Check(check.Directory, scope.Ref, includes)
	}
	scope.ContractErr = err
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
