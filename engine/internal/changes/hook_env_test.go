package changes

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// Git exports GIT_DIR and GIT_INDEX_FILE to the hooks of a linked worktree, and the installed pre-commit hook runs
// `check --staged` from the project's folder.
func TestStagedChangesInALinkedWorktreeHookFromASubfolder(t *testing.T) {
	for _, relativePaths := range []bool{false, true} {
		t.Run(fmt.Sprintf("relative paths %t", relativePaths), func(t *testing.T) { checkLinkedWorktreeHook(t, relativePaths) })
	}
}

func checkLinkedWorktreeHook(t *testing.T, relativePaths bool) {
	t.Helper()
	root := newRepository(t)
	write(t, root, "web/a.ts", fourLines)
	commitAll(t, root)
	linked := filepath.Join(t.TempDir(), "linked")
	git(t, root, "worktree", "add", "-q", linked)
	write(t, linked, "web/a.ts", strings.Replace(fourLines, "two = 2", "two = 20", 1))
	git(t, linked, "add", ".")
	gitDirectory := strings.TrimSpace(git(t, linked, "rev-parse", "--absolute-git-dir"))
	if relativePaths {
		relative, err := filepath.Rel(gitDirectory, filepath.Join(linked, ".git"))
		if err != nil {
			t.Fatal(err)
		}
		write(t, gitDirectory, "gitdir", filepath.ToSlash(relative)+"\n")
	}
	t.Setenv("GIT_DIR", gitDirectory)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(gitDirectory, "index"))

	project := filepath.Join(linked, "web")
	source, _, err := CollectProjectChangedLines(SourceChangeOptions{Staged: true}, project, project)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := source[system.FileKey(filepath.Join(project, "a.ts"))]; !ok {
		t.Errorf("source changes = %v", source)
	}
	maint, _, err := ReadMaintChangedRanges(project, Selection{Staged: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(maint.Files) != 1 || maint.Files[0] != "a.ts" {
		t.Errorf("maint changes = %v", maint.Files)
	}
}

func TestStagedChangesInAHookOfTheMainWorktreeFromASubfolder(t *testing.T) {
	root := newRepository(t)
	write(t, root, "web/a.ts", fourLines)
	commitAll(t, root)
	write(t, root, "web/a.ts", strings.Replace(fourLines, "two = 2", "two = 20", 1))
	git(t, root, "add", ".")
	t.Setenv("GIT_INDEX_FILE", ".git/index")

	project := filepath.Join(root, "web")
	source, _, err := CollectProjectChangedLines(SourceChangeOptions{Staged: true}, project, project)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := source[system.FileKey(filepath.Join(project, "a.ts"))]; !ok {
		t.Errorf("source changes = %v", source)
	}
}
