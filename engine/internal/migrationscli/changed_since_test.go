package migrationscli

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
	command.Dir = dir
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func TestChangedFilesSinceIncludesTypeChanges(t *testing.T) {
	dir := t.TempDir()
	file := writeFile(t, dir, "001.sql", "target.sql")
	gitIn(t, dir, "init", "-q", "-b", "main")
	// Record the old link mode directly so the fixture also works on Windows.
	link := gitIn(t, dir, "hash-object", "-w", "001.sql")
	gitIn(t, dir, "update-index", "--add", "--cacheinfo", "120000", link, "001.sql")
	gitIn(t, dir, "commit", "-qm", "base")
	writeFile(t, dir, "001.sql", "SELECT 1;")
	source := gitIn(t, dir, "hash-object", "-w", "001.sql")
	gitIn(t, dir, "update-index", "--cacheinfo", "100644", source, "001.sql")

	changed, err := changedFilesSince("HEAD", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !changed[canonicalPath(file)] {
		t.Errorf("missing replacement migration in %v", changed)
	}
}

func TestDisplayPathWithDotPrefixedName(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "..migrations", "001.sql")
	if got := displayPath(file, root); got != "..migrations/001.sql" {
		t.Errorf("displayPath = %q", got)
	}
}

func TestChangedFilesSinceListsEditsCommitsAndUntrackedFiles(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "migrations/001.sql", "SELECT 1;")
	writeFile(t, dir, "migrations/002.sql", "SELECT 2;")
	gitIn(t, dir, "init", "-q", "-b", "main")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "base")
	gitIn(t, dir, "checkout", "-q", "-b", "feature")
	writeFile(t, dir, "migrations/002.sql", "SELECT 22;")
	writeFile(t, dir, "migrations/003.sql", "SELECT 3;")
	gitIn(t, dir, "add", "migrations/003.sql")
	gitIn(t, dir, "commit", "-qm", "feature")
	writeFile(t, dir, "migrations/004.sql", "SELECT 4;")

	changed, err := changedFilesSince("main", filepath.Join(dir, "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for file := range changed {
		names = append(names, filepath.Base(file))
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"002.sql", "003.sql", "004.sql"}) {
		t.Errorf("changed %v", names)
	}
}

func TestChangedFilesSinceIgnoresPureMovesWithRenameDetectionDisabled(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "001.sql", "SELECT 1;\n")
	writeFile(t, dir, "002.sql", "SELECT 2;\nSELECT 3;\nSELECT 4;\n")
	gitIn(t, dir, "init", "-q", "-b", "main")
	gitIn(t, dir, "config", "diff.renames", "false")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "base")
	gitIn(t, dir, "mv", "001.sql", "moved.sql")
	gitIn(t, dir, "mv", "002.sql", "edited.sql")
	edited := writeFile(t, dir, "edited.sql", "SELECT 2;\nSELECT 3;\nSELECT 5;\n")

	changed, err := changedFilesSince("HEAD", dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 1 || !changed[canonicalPath(edited)] {
		t.Errorf("expected only the edited migration, got %v", changed)
	}
}

func TestChangedFilesSinceErrors(t *testing.T) {
	repository := t.TempDir()
	writeFile(t, repository, "a.sql", "SELECT 1;")
	gitIn(t, repository, "init", "-q", "-b", "main")
	gitIn(t, repository, "add", ".")
	gitIn(t, repository, "commit", "-qm", "base")
	marker := filepath.Join(repository, "injected")
	for _, test := range []struct{ dir, ref, want string }{
		{repository, "--output=" + marker, `refs starting with "-" are rejected`},
		{repository, "", "needs a git ref"},
		{repository, "origin/main", "fetch full history"},
		{repository, "main;touch x", "fetch full history"},
		{t.TempDir(), "main", "needs a git repository"},
	} {
		if _, err := changedFilesSince(test.ref, test.dir); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%q: error %v, want %q", test.ref, err, test.want)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the option-like ref reached git")
	}
}
