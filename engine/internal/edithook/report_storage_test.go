package edithook

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Feedback too large for the agent is only pointed to when the whole report was saved somewhere private.
func TestFeedbackThatCannotBeSavedSaysSo(t *testing.T) {
	root := project(t, strings.Replace(findingScript, "'slow'", "'x'.repeat(51000)", 1))
	run := func(temporary string) string {
		t.Helper()
		environment := map[string]string{"TEMP": temporary, "TMP": temporary, "TMPDIR": temporary}
		return runHook(t, root, "claude", edit(root, "src/a.ts"), environment, nil).stdout
	}
	unsaved := func(got, why string) {
		t.Helper()
		if !strings.Contains(got, `"reason":"Loadwise feedback is incomplete: the full report could not be saved. Rerun`) || len(got) > 10_000 {
			t.Errorf("%s: %.300q", why, got)
		}
	}
	entries := func(directory string) []os.DirEntry {
		t.Helper()
		found, err := os.ReadDir(directory)
		if err != nil {
			t.Fatal(err)
		}
		return found
	}

	writeFile(t, root, "not-a-directory", "keep")
	unsaved(run(filepath.Join(root, "not-a-directory")), "the temporary folder is a file")
	if content, err := os.ReadFile(filepath.Join(root, "not-a-directory")); err != nil || string(content) != "keep" {
		t.Error("the file was changed", string(content), err)
	}

	inside := filepath.Join(root, "report-storage")
	if err := os.Mkdir(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	unsaved(run(inside), "the temporary folder is inside the project")
	if found := entries(inside); len(found) != 0 {
		t.Error("something was written into the project", found)
	}

	temporary := t.TempDir()
	write := writeReport
	t.Cleanup(func() { writeReport = write })
	writeReport = func(file *os.File, content string) error {
		if err := write(file, "partial report"); err != nil {
			t.Error(err)
		}
		return errors.New("report storage failed")
	}
	unsaved(run(temporary), "the write failed half way")
	writeReport = write
	reports := entries(temporary)
	if len(reports) != 1 || len(entries(filepath.Join(temporary, reports[0].Name()))) != 0 {
		t.Fatal("a partial report was left", reports)
	}

	redirected, target := t.TempDir(), t.TempDir()
	link(t, filepath.Join(redirected, reports[0].Name()), target)
	decoy := filepath.Join(target, "feedback-00000000-0000-0000-0000-000000000000.txt")
	writeFile(t, target, filepath.Base(decoy), "keep")
	if err := os.Chtimes(decoy, time.Unix(0, 0), time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	unsaved(run(redirected), "the report folder is a link")
	if content, err := os.ReadFile(decoy); err != nil || string(content) != "keep" || len(entries(target)) != 1 {
		t.Error("the linked folder was written or swept", string(content), err, entries(target))
	}
}

func TestAnUnreadableTemplateProbeKeepsTheSourceChecks(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone.ts")
	checkers := []string{}
	for _, each := range checksForEdit(missing, missing, "gone.ts", false) {
		checkers = append(checkers, each.args[0])
	}
	if strings.Join(checkers, " ") != "perf sec rel maint" {
		t.Error(checkers)
	}
}
