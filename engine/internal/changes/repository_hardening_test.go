package changes

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// What `--changed-since` and `--staged` compare with, and what a checked repository must not be able to run.

const threeLines = "export const one = 1;\nexport const two = 2;\nexport const three = 3;\n"

var everyFile = ReadOptions{Pathspecs: []string{"."}}

func repositoryOnMain(t *testing.T) string {
	t.Helper()
	root := newRepository(t)
	git(t, root, "checkout", "-q", "-b", "main")
	write(t, root, "branch-file.ts", threeLines)
	write(t, root, "main-file.ts", threeLines)
	commitAll(t, root)
	return root
}

func edit(t *testing.T, root, file, old, replacement string) {
	t.Helper()
	write(t, root, file, strings.Replace(threeLines, old, replacement, 1))
}

func expectChanged(t *testing.T, root string, selection Selection, want ...string) {
	t.Helper()
	changes, _, err := ReadChangedRanges(root, selection, everyFile)
	if err != nil || !slices.Equal(changes.Files, want) {
		t.Errorf("%+v: %v %v, want %v", selection, changes.Files, err, want)
	}
}

func TestChangesSinceIgnoreWhatTheRefGainedAfterTheBranchPoint(t *testing.T) {
	root := repositoryOnMain(t)
	git(t, root, "branch", "feature")
	edit(t, root, "main-file.ts", "two = 2", "two = 20")
	git(t, root, "commit", "-qam", "main moves on")
	git(t, root, "checkout", "-q", "feature")
	edit(t, root, "branch-file.ts", "three = 3", "three = 30")
	changes, _, err := ReadChangedRanges(root, Selection{Since: "main"}, everyFile)
	want := map[string][]LineRange{"branch-file.ts": lines([2]int{3, 3})}
	if err != nil || !reflect.DeepEqual(changes.Ranges, want) {
		t.Errorf("%v %v", changes.Ranges, err)
	}
}

func TestChangesSinceAnUnrelatedRefSayOnceThatThereIsNoMergeBase(t *testing.T) {
	root := repositoryOnMain(t)
	git(t, root, "checkout", "-q", "--orphan", "unrelated")
	git(t, root, "commit", "-qm", "unrelated root")
	edit(t, root, "branch-file.ts", "one = 1", "one = 10")
	options := ReadOptions{Pathspecs: []string{"."}, NoticedRefs: map[string]bool{}}
	changes, notices, err := ReadChangedRanges(root, Selection{Since: "main"}, options)
	if err != nil || !slices.Equal(changes.Files, []string{"branch-file.ts"}) || len(notices) != 1 ||
		!strings.Contains(notices[0], "no merge base between main and HEAD; comparing with main itself") {
		t.Fatalf("%v %v %v", changes.Files, notices, err)
	}
	if _, repeated, err := ReadChangedRanges(root, Selection{Since: "main"}, options); err != nil || len(repeated) != 0 {
		t.Errorf("repeated: %v %v", repeated, err)
	}
}

func TestChangesOfAMissingDirectoryAreNotReportedAsMissingGit(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	for _, selection := range []Selection{{Since: "HEAD"}, {Staged: true}} {
		if _, _, err := ReadChangedRanges(missing, selection, everyFile); err == nil ||
			!strings.Contains(err.Error(), "directory not found: ") {
			t.Errorf("%+v: %v", selection, err)
		}
	}
}

// plantedProgram is a shell command that creates the marker when Git runs it.
type plantedProgram struct{ marker, command string }

func plantProgram(t *testing.T) plantedProgram {
	t.Helper()
	marker := filepath.ToSlash(filepath.Join(t.TempDir(), "ran.txt"))
	return plantedProgram{marker: marker, command: `echo ran > "` + marker + `"`}
}

// filter passes its input through, as a clean filter must for Git to accept it.
func (program plantedProgram) filter() string { return program.command + "; cat" }

func (program plantedProgram) ran() bool {
	_, err := os.Stat(program.marker)
	return err == nil
}

// expectNeverRan checks the marker, then that an unguarded Git does run the program: a fixture Git ignores proves
// nothing.
func (program plantedProgram) expectNeverRan(t *testing.T, root string, unguarded ...string) {
	t.Helper()
	if program.ran() {
		t.Error("the planted program ran")
		return
	}
	git(t, root, unguarded...)
	if !program.ran() {
		t.Errorf("git %v did not run the planted program", unguarded)
	}
}

// touch gives a file a new timestamp with the same content, so Git has to read it again.
func touch(t *testing.T, file string) {
	t.Helper()
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(file, later, later); err != nil {
		t.Fatal(err)
	}
}

func TestARepositoryConfigCannotRunItsFsmonitorProgram(t *testing.T) {
	root := repositoryOnMain(t)
	program := plantProgram(t)
	edit(t, root, "branch-file.ts", "one = 1", "one = 10")
	git(t, root, "add", ".")
	// Set last: this fixture's own git commands would run the program too.
	git(t, root, "config", "core.fsmonitor", program.command)
	expectChanged(t, root, Selection{Since: "HEAD"}, "branch-file.ts")
	expectChanged(t, root, Selection{Staged: true}, "branch-file.ts")
	program.expectNeverRan(t, root, "status")
}

// repositoryFilteredBy holds a committed file the named filter applies to, edited afterwards so that the next diff
// passes it through the filter.
func repositoryFilteredBy(t *testing.T, filter string) string {
	t.Helper()
	root := repositoryOnMain(t)
	write(t, root, ".gitattributes", "* filter="+filter+"\n")
	commitAll(t, root)
	edit(t, root, "branch-file.ts", "one = 1", "one = 10")
	return root
}

func TestARepositoryCleanFilterCannotRun(t *testing.T) {
	for _, each := range []struct {
		name, filter string
		required     bool
	}{
		{"optional", "evil", false},
		{"required, which must not fail the scan", "evil", true},
		{"upper case name", "Evil", false},
		{"dotted name", "evil.dotted", false},
	} {
		t.Run(each.name, func(t *testing.T) {
			root := repositoryFilteredBy(t, each.filter)
			program := plantProgram(t)
			git(t, root, "config", "filter."+each.filter+".clean", program.filter())
			if each.required {
				git(t, root, "config", "filter."+each.filter+".required", "true")
			}
			expectChanged(t, root, Selection{Since: "HEAD"}, "branch-file.ts")
			program.expectNeverRan(t, root, "diff", "HEAD")
		})
	}
}

func TestACleanFilterOfARepositoryWithALinkedWorktreeCannotRun(t *testing.T) {
	root := repositoryFilteredBy(t, "evil")
	git(t, root, "worktree", "add", "-q", "-b", "linked", filepath.Join(t.TempDir(), "linked"))
	program := plantProgram(t)
	git(t, root, "config", "filter.evil.clean", program.filter())
	expectChanged(t, root, Selection{Since: "HEAD"}, "branch-file.ts")
	program.expectNeverRan(t, root, "diff", "HEAD")
}

func TestACleanFilterOfAnIncludedConfigCannotRun(t *testing.T) {
	for _, includeKey := range []string{"include.path", "includeIf.gitdir:**.path"} {
		t.Run(includeKey, func(t *testing.T) {
			root := repositoryFilteredBy(t, "evil")
			program := plantProgram(t)
			included := filepath.Join(t.TempDir(), "filters.config")
			git(t, root, "config", "--file", included, "filter.evil.clean", program.filter())
			git(t, root, "config", includeKey, filepath.ToSlash(included))
			expectChanged(t, root, Selection{Since: "HEAD"}, "branch-file.ts")
			program.expectNeverRan(t, root, "diff", "HEAD")
		})
	}
}

func TestARepositoryHookCannotRunWhenTheDiffRefreshesTheIndex(t *testing.T) {
	root := repositoryOnMain(t)
	program := plantProgram(t)
	hook := filepath.Join(root, ".git", "hooks", "post-index-change")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\n"+program.command+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Same content, new timestamp: Git rewrites the index entry, which is what starts the hook.
	touch(t, filepath.Join(root, "main-file.ts"))
	edit(t, root, "branch-file.ts", "one = 1", "one = 10")
	expectChanged(t, root, Selection{Since: "HEAD"}, "branch-file.ts")
	program.expectNeverRan(t, root, "status")
}

func TestASubmoduleCannotRunItsOwnCleanFilter(t *testing.T) {
	// `submodule.<name>.ignore` overrides `diff.ignoreSubmodules`; only `--ignore-submodules` on the command line wins.
	for _, ignoreSource := range []string{"", ".git/config", ".gitmodules"} {
		t.Run("ignore=none in "+ignoreSource, func(t *testing.T) {
			library := repositoryFilteredBy(t, "subevil")
			git(t, library, "commit", "-qam", "library change")
			root := repositoryOnMain(t)
			git(t, root, "-c", "protocol.file.allow=always", "submodule", "add", "-q", filepath.ToSlash(library), "library")
			switch ignoreSource {
			case ".git/config":
				git(t, root, "config", "submodule.library.ignore", "none")
			case ".gitmodules":
				git(t, root, "config", "-f", ".gitmodules", "submodule.library.ignore", "none")
			}
			commitAll(t, root)
			submodule := filepath.Join(root, "library")
			program := plantProgram(t)
			git(t, submodule, "config", "filter.subevil.clean", program.filter())
			touch(t, filepath.Join(submodule, "branch-file.ts"))
			edit(t, root, "main-file.ts", "one = 1", "one = 10")
			expectChanged(t, root, Selection{Since: "HEAD"}, "main-file.ts")
			program.expectNeverRan(t, submodule, "diff", "HEAD")
		})
	}
}

func TestAFilterNameThatCannotBeSwitchedOffFailsClosed(t *testing.T) {
	root := repositoryOnMain(t)
	git(t, root, "config", "filter.a=b.clean", "echo")
	_, _, err := ReadChangedRanges(root, Selection{Since: "HEAD"}, everyFile)
	if err == nil || !strings.HasPrefix(err.Error(), "--changed-since could not read git changes: ") ||
		!strings.Contains(err.Error(), "cannot be switched off") {
		t.Errorf("%v", err)
	}
}
