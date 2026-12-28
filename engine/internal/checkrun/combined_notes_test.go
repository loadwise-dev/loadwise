package checkrun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// lockedCheckout is a committed project with src/locked, a folder this account cannot list.
func lockedCheckout(t *testing.T) string {
	t.Helper()
	project := writeProject(t, map[string]string{"package.json": `{"name":"fixture"}`, "tsconfig.json": `{"include":["src"]}`,
		"src/a.ts": "export const a = 1;\n"})
	commitProject(t, project, modeCase{})
	locked := filepath.Join(project, "src", "locked")
	if err := os.Mkdir(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "new.ts"), []byte("export const b = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	denyListing(t, locked)
	return project
}

// The dismissals cannot be judged without the folder, and the failure takes the reports with it.
func TestUncheckedDismissalsNameTheFolderThatStoppedThem(t *testing.T) {
	result := runMode(t, lockedCheckout(t), []string{"--only", "perf,maint", "--report-unused-dismissals"})
	if result.Code != invalidInputCode || strings.Count(result.Stderr, "Note: src/locked: Could not list directory (E") != 1 ||
		!strings.Contains(result.Stderr, "Unused dismissals were not checked.") {
		t.Errorf("exit %d\n%s", result.Code, result.Stderr)
	}
}

func TestChangedLinesNameAFolderGitCouldNotSearchForNewFiles(t *testing.T) {
	project := lockedCheckout(t)
	for scope, want := range map[string]int{"--uncommitted": 1, "--staged": 0} {
		result := runMode(t, project, []string{"--only", "perf,rel,maint", scope})
		if got := strings.Count(result.Stderr, "locked, so new files in it were not checked."); result.Code != 0 || got != want {
			t.Errorf("%s: exit %d, the folder is named %d times, want %d\n%s", scope, result.Code, got, want, result.Stderr)
		}
	}
}

// Two checkers that do not apply are no report, so the others are named as well.
func TestCheckersSkippedForLackOfAConfigAreNamedBesideOnesThatDoNotApply(t *testing.T) {
	result := runMode(t, writeProject(t, nil), nil)
	for _, title := range []string{"Performance", "Reliability", "Security"} {
		if !strings.Contains(result.Stdout, title+" skipped (no JavaScript or TypeScript files).") {
			t.Errorf("%s is not named:\n%s", title, result.Stdout)
		}
	}
}
