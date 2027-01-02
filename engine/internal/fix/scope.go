package fix

// --workspace, --staged, --uncommitted and --changed-since limit what is edited.

import (
	"fmt"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/changes"
	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// Scope is the part of the project a run may edit.
type Scope struct {
	// Caller is where relative workspace selectors were entered. Git and edits use Directory.
	Caller     string
	Directory  string
	Workspaces []string
	Staged     bool
	// Ref is the commit whose changed lines may be edited, nil for every line.
	Ref *string
}

// Guard keeps edits inside a scope. A nil Guard allows every edit.
type Guard struct {
	scope     Scope
	directory string
	// roots are the real folders of the selected packages; hasRoots is false when none was selected.
	roots    []string
	hasRoots bool
	// ranges are the changed lines by file key, nil when lines are not limited.
	ranges map[string][]changes.LineRange
	// noticed are the refs a notice was already given for.
	noticed map[string]bool
	note    func(string)
}

// NewGuard is nil for a scope that limits nothing. note receives notices for standard error.
func NewGuard(scope Scope, note func(string)) (*Guard, error) {
	limitsLines := scope.Staged || scope.Ref != nil
	if len(scope.Workspaces) == 0 && !limitsLines {
		return nil, nil
	}
	guard := &Guard{scope: scope, noticed: map[string]bool{}, note: note}
	var err error
	if guard.roots, err = guard.workspaceRoots(); err != nil {
		return nil, err
	}
	guard.hasRoots = len(scope.Workspaces) > 0
	// Git reports paths relative to its working directory; fix targets use physical paths.
	if guard.directory, err = fixwrite.RealTarget(scope.Directory); err != nil || !limitsLines {
		return guard, err
	}
	guard.ranges, err = guard.currentRanges()
	return guard, err
}

func (guard *Guard) workspaceRoots() ([]string, error) {
	if len(guard.scope.Workspaces) == 0 {
		return nil, nil
	}
	caller := guard.scope.Caller
	if caller == "" {
		caller = guard.scope.Directory
	}
	folders, err := workspace.SelectedDirectoriesFrom(caller, guard.scope.Directory, guard.scope.Workspaces)
	if err != nil {
		return nil, err
	}
	roots := make([]string, len(folders))
	for index, folder := range folders {
		if roots[index], err = fixwrite.RealTarget(fixwrite.Resolve(guard.scope.Directory, folder)); err != nil {
			return nil, err
		}
	}
	return roots, nil
}

func (guard *Guard) currentRanges() (map[string][]changes.LineRange, error) {
	options := changes.SourceChangeOptions{Staged: guard.scope.Staged, AllFiles: true, NoticedRefs: guard.noticed}
	if guard.scope.Ref != nil {
		options.Ref = *guard.scope.Ref
	}
	changed, notices, err := changes.CollectChangedLines(options, guard.directory)
	for _, notice := range notices {
		guard.note(notice)
	}
	if err != nil || !guard.scope.Staged {
		return changed, err
	}
	// Staged ranges use index coordinates; a partially staged working file can have different lines there.
	args := []string{"diff", "--relative", "--name-only", "--no-renames", "-z", "--", "."}
	defer scanservice.EnableGit()()
	unstaged := system.RunGit(guard.directory, args, system.GitRunOptions{UseCwd: true})
	if unstaged.Error != nil {
		return nil, unstaged.Error
	}
	if !unstaged.OK {
		return nil, fmt.Errorf("Command failed: git %s\n%s", strings.Join(args, " "), unstaged.Stderr)
	}
	for name := range strings.SplitSeq(unstaged.Stdout, "\x00") {
		if name != "" {
			delete(changed, system.FileKey(fixwrite.Resolve(guard.directory, name)))
		}
	}
	return changed, nil
}

func inFolders(folders []string, file string) bool {
	return slices.ContainsFunc(folders, func(folder string) bool { return system.IsPathInsideOrEqual(folder, file) })
}

// allows is true when every change stays inside the scope.
func (guard *Guard) allows(proposed []edit.Change) (bool, error) {
	if guard == nil {
		return true, nil
	}
	for _, change := range proposed {
		file, err := fixwrite.RealTarget(fixwrite.Resolve(guard.directory, change.File))
		if err != nil {
			return false, err
		}
		if guard.hasRoots && !inFolders(guard.roots, file) {
			return false, nil
		}
		if guard.ranges == nil {
			continue
		}
		first, last := HunkRange(change)
		if change.Create || !slices.ContainsFunc(guard.ranges[system.FileKey(file)], func(changed changes.LineRange) bool {
			return changed.Start <= first && last <= changed.End
		}) {
			return false, nil
		}
	}
	return true, nil
}

// preservesOutside checks changed rows, not just surviving text: a generated insertion can contain a copy of an
// untouched block that a later edit accidentally modified.
func preservesOutside(before, after string, ranges []changes.LineRange) bool {
	rows, output := strings.Split(before, "\n"), strings.Split(after, "\n")
	if len(ranges) > 1 {
		if hunks, compared := edit.LineHunks(rows, output); compared {
			return !slices.ContainsFunc(hunks, func(hunk edit.Hunk) bool {
				return !slices.ContainsFunc(ranges, func(changed changes.LineRange) bool {
					return changed.Start-1 <= hunk.Start && hunk.End <= changed.End
				})
			})
		}
		// Beyond the diff budget only edits that keep every line's number are accepted.
		if len(rows) != len(output) {
			return false
		}
	}
	cursor := 0
	for _, changed := range ranges {
		for ; cursor < changed.Start-1 && cursor < len(rows); cursor++ {
			if cursor >= len(output) || rows[cursor] != output[cursor] {
				return false
			}
		}
		cursor = min(len(rows), changed.End)
	}
	suffix := len(rows) - cursor
	if len(output)-suffix < ranges[0].Start-1 {
		return false
	}
	return suffix == 0 || slices.Equal(rows[cursor:], output[len(output)-suffix:])
}

// Validate stops the write when the final edits leave the scope. A link can be retargeted, and the index or the ref can
// change, after the fixes were selected.
func (guard *Guard) Validate(updates []fixwrite.Edit) error {
	if guard == nil {
		return nil
	}
	roots, err := guard.workspaceRoots()
	if err != nil {
		return err
	}
	files := make([]string, len(updates))
	for index, update := range updates {
		if files[index], err = fixwrite.RealTarget(update.File); err != nil {
			return err
		}
		if guard.hasRoots && !inFolders(roots, files[index]) {
			return fixwrite.UsageError(update.File + " is outside the selected workspace. No fixes applied. Rescan the workspace.")
		}
	}
	if len(updates) == 0 || guard.ranges == nil {
		return nil
	}
	latest, err := guard.currentRanges()
	if err != nil {
		return err
	}
	for index, update := range updates {
		permitted := latest[system.FileKey(files[index])]
		if len(permitted) == 0 || update.Before == nil || !preservesOutside(*update.Before, *update.After, permitted) {
			return fixwrite.UsageError("Final edits to " + update.File +
				" extend outside the verified changed lines. No fixes applied. Review the diff and rescan.")
		}
	}
	return nil
}
