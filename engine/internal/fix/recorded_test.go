package fix

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// interceptRenames asks before each file is put in place. An error stops that step.
func interceptRenames(t *testing.T, before func(to string) error) {
	t.Helper()
	original := fixwrite.Rename
	t.Cleanup(func() { fixwrite.Rename = original })
	fixwrite.Rename = func(from, to string) error {
		if err := before(to); err != nil {
			return err
		}
		return original(from, to)
	}
}

// busyError is what the system answers while another program has a file open.
func busyError() error {
	if runtime.GOOS == "windows" {
		const sharingViolation = syscall.Errno(32)
		return sharingViolation
	}
	return syscall.EBUSY
}

// linkFolder makes a folder link: a junction on Windows, which needs no privilege.
func linkFolder(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		return
	}
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("no junction: %s", output)
	}
}

// historyHome keeps the review history of a test apart from the user's.
func historyHome(t *testing.T) string {
	t.Helper()
	state := t.TempDir()
	for _, name := range []string{"LOCALAPPDATA", "XDG_STATE_HOME", "HOME", "USERPROFILE"} {
		t.Setenv(name, state)
	}
	t.Setenv("LOADWISE_AGENT", "0")
	return state
}

var recordedFiles = []string{"first.txt", "second.txt"}

// recordedProject has two files that one fix edits, and its history is on.
func recordedProject(t *testing.T) (root, history string, finding *jsv.Object) {
	t.Helper()
	historyHome(t)
	root = project(t, map[string]string{"package.json": "{}", "first.txt": "original\n", "second.txt": "original\n"})
	history, err := fixhistory.Enable(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, history, fixOf("test", replace("first.txt", 1, "original", "updated"), replace("second.txt", 1, "original", "updated"))
}

func applyRecorded(root string, finding *jsv.Object) (stdout string, err error) {
	var output, notes bytes.Buffer
	session := &Session{Cwd: root, Stdout: &output, Stderr: &notes}
	_, err = session.fix(&command{scope: Scope{Directory: root}, approval: ApprovedEach, json: true, recordReversal: true},
		Selection{Findings: []*jsv.Object{finding}, ByID: true}, false)
	return output.String(), err
}

func receipts(t *testing.T, history string) []string {
	t.Helper()
	entries, err := os.ReadDir(history)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, entry := range entries {
		if id, isReceipt := strings.CutSuffix(entry.Name(), ".json"); isReceipt {
			found = append(found, id)
		}
	}
	return found
}

func requireTexts(t *testing.T, root string, expected ...string) {
	t.Helper()
	for index, name := range recordedFiles {
		if text := textOf(t, root, name); text != expected[index] {
			t.Errorf("%s: %q, expected %q", name, text, expected[index])
		}
	}
}

func requireState(t *testing.T, root, id, expected string) {
	t.Helper()
	receipt, err := fixhistory.ReadReversal(root, id)
	if err != nil || receipt.State != expected {
		t.Errorf("the receipt of %s is %+v, %v; expected %s", id, receipt, err, expected)
	}
}

func reverseNow(root, id string) error {
	_, err := Run(&Session{Cwd: root, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}, []string{"--reverse", id, "--apply", "--json"})
	return err
}

// What undoes a run is saved before the run changes a file, and nobody can use it while the run is under way.
func TestRecordedApplySavesItsEvidenceFirst(t *testing.T) {
	root, history, finding := recordedProject(t)
	first, asked := filepath.Join(root, "first.txt"), false
	interceptRenames(t, func(to string) error {
		if to != first {
			return nil
		}
		asked = true
		saved := receipts(t, history)
		if len(saved) != 1 {
			t.Fatalf("receipts before the first write: %q", saved)
		}
		requireState(t, root, saved[0], "applying")
		report, err := fixhistory.Report(root, nil)
		if text := jsv.MustStringify(report, 0); err != nil || !strings.Contains(text, `"applied":[]`) || !strings.Contains(text, `"planned":[{"id":"test"`) {
			t.Errorf("history %s, %v", text, err)
		}
		if err := reverseNow(root, saved[0]); err == nil || !strings.Contains(err.Error(), "already in progress") {
			t.Errorf("a reversal during the run: %v", err)
		}
		return nil
	})
	if _, err := applyRecorded(root, finding); err != nil || !asked {
		t.Fatal(err, asked)
	}
	requireTexts(t, root, "updated\n", "updated\n")
	requireState(t, root, receipts(t, history)[0], "applied")
}

func TestFailedRecordedApply(t *testing.T) {
	for name, ownerEdits := range map[string]bool{"put back": false, "a file that cannot be put back": true} {
		t.Run(name, func(t *testing.T) {
			root, history, finding := recordedProject(t)
			failure := errors.New("write failure")
			interceptRenames(t, func(to string) error {
				if to != filepath.Join(root, "second.txt") {
					return nil
				}
				if ownerEdits {
					put(t, "owner edit\n", root, "first.txt")
				}
				return failure
			})
			if _, err := applyRecorded(root, finding); !errors.Is(err, failure) || strings.Contains(err.Error(), "could not be restored") != ownerEdits {
				t.Error(err)
			}
			saved := receipts(t, history)
			if !ownerEdits {
				requireTexts(t, root, "original\n", "original\n")
				if len(saved) != 0 {
					t.Errorf("receipts of a run that changed nothing: %q", saved)
				}
				return
			}
			requireTexts(t, root, "owner edit\n", "original\n")
			if len(saved) != 1 {
				t.Fatalf("receipts %q", saved)
			}
			requireState(t, root, saved[0], "applying")
		})
	}
}

func TestNothingIsWrittenWhenTheEvidenceCannotBeSaved(t *testing.T) {
	state := historyHome(t)
	root := project(t, map[string]string{"package.json": "{}", "first.txt": "original\n", "second.txt": "original\n"})
	// The state folder is a file, so no history can be made in it.
	blocked := put(t, "", state, "blocked")
	for _, name := range []string{"LOCALAPPDATA", "XDG_STATE_HOME"} {
		t.Setenv(name, blocked)
	}
	finding := fixOf("test", replace("first.txt", 1, "original", "updated"), replace("second.txt", 1, "original", "updated"))
	if _, err := applyRecorded(root, finding); err == nil {
		t.Error("the run went on without a receipt")
	}
	requireTexts(t, root, "original\n", "original\n")
}

func TestFailedReversalStaysPossible(t *testing.T) {
	root, history, finding := recordedProject(t)
	if _, err := applyRecorded(root, finding); err != nil {
		t.Fatal(err)
	}
	id := receipts(t, history)[0]
	failing := true
	interceptRenames(t, func(to string) error {
		if failing && to == filepath.Join(root, "second.txt") {
			return errors.New("reversal failure")
		}
		return nil
	})
	if err := reverseNow(root, id); err == nil || !strings.Contains(err.Error(), "reversal failure") {
		t.Error(err)
	}
	requireTexts(t, root, "updated\n", "updated\n")
	requireState(t, root, id, "applied")
	failing = false
	if err := reverseNow(root, id); err != nil {
		t.Error(err)
	}
	requireTexts(t, root, "original\n", "original\n")
}

func lastRun(t *testing.T, root string) *jsv.Object {
	t.Helper()
	report, err := fixhistory.Report(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	runs, _ := report.Array("runs")
	if len(runs) == 0 {
		return nil
	}
	return runs[len(runs)-1].(*jsv.Object)
}

func idsIn(run *jsv.Object, group string) string {
	items, _ := run.Array(group)
	return ids(objectsOf(items))
}

// `<checker> --fix` writes each finding by itself, so a failure only takes back the files of that finding.
func TestCheckerFixTakesBackOnlyTheFailedFinding(t *testing.T) {
	for _, checker := range []string{"perf", maintCommand} {
		for name, ownerEdits := range map[string]bool{"put back": false, "a file that cannot be put back": true} {
			t.Run(checker+" "+name, func(t *testing.T) {
				root := project(t, map[string]string{"package.json": "{}", "first.txt": "original\n", "second.txt": "original\n", "independent.txt": "previous\n"})
				interceptRenames(t, func(to string) error {
					if to != filepath.Join(root, "second.txt") {
						return nil
					}
					if ownerEdits {
						put(t, "owner edit\n", root, "first.txt")
					}
					return errors.New("write failure")
				})
				both := fixOf("both", replace("first.txt", 1, "original", "updated"), replace("second.txt", 1, "original", "updated"))
				code, stdout, err := checkerCase{checker: checker, options: named("alone,both"), agent: true}.run(t, root,
					inFiles("first.txt", fixOf("alone", replace("independent.txt", 1, "previous", "accepted")), both)...)
				if err != nil || code != 2 || !strings.Contains(stdout, "write failure") || strings.Contains(stdout, "could not be restored") != ownerEdits {
					t.Errorf("exit %d, %v\n%s", code, err, stdout)
				}
				if text := textOf(t, root, "independent.txt"); text != "accepted\n" {
					t.Errorf("independent.txt %q", text)
				}
				first, planned := "original\n", ""
				if ownerEdits {
					first, planned = "owner edit\n", "both"
				}
				requireTexts(t, root, first, "original\n")
				if run := lastRun(t, root); run == nil || idsIn(run, "applied") != "alone" || idsIn(run, "failed") != "both" || idsIn(run, "planned") != planned {
					t.Errorf("history %s", jsv.MustStringify(run, 0))
				}
			})
		}
	}
}

// With --workspace the edits of all findings are one batch.
func TestScopedMaintFixIsOneBatch(t *testing.T) {
	const scope = `,"workspace":["app"]`
	files := func() map[string]string {
		return map[string]string{"package.json": `{"workspaces":["app"]}`, "app/package.json": `{"name":"app"}`, "app/first.txt": "original\n", "app/second.txt": "original\n"}
	}
	findings := func() []*jsv.Object {
		return inFiles("app/first.txt", fixOf("first", replace("app/first.txt", 1, "original", "updated")), fixOf("second", replace("app/second.txt", 1, "original", "updated")))
	}
	for name, sample := range map[string]struct {
		fails, ownerEdits   bool
		code                int
		first, second, plan string
	}{
		"applied":                        {code: 0, first: "updated\n", second: "updated\n"},
		"put back":                       {fails: true, code: 2, first: "original\n", second: "original\n"},
		"a file that cannot be put back": {fails: true, ownerEdits: true, code: 2, first: "owner edit\n", second: "original\n", plan: "first,second"},
	} {
		t.Run(name, func(t *testing.T) {
			root := project(t, files())
			interceptRenames(t, func(to string) error {
				if !sample.fails || to != filepath.Join(root, "app", "second.txt") {
					return nil
				}
				if sample.ownerEdits {
					put(t, "owner edit\n", root, "app", "first.txt")
				}
				return errors.New("write failure")
			})
			code, stdout, err := checkerCase{checker: maintCommand, options: named("first,second") + scope, agent: true}.run(t, root, findings()...)
			if err != nil || code != sample.code {
				t.Errorf("exit %d, %v\n%s", code, err, stdout)
			}
			if first, second := textOf(t, root, "app/first.txt"), textOf(t, root, "app/second.txt"); first != sample.first || second != sample.second {
				t.Errorf("first %q, second %q", first, second)
			}
			run := lastRun(t, root)
			switch {
			case !sample.fails:
				if run == nil || idsIn(run, "applied") != "first,second" {
					t.Errorf("history %v", run)
				}
			case sample.plan == "":
				if run != nil {
					t.Errorf("history of a run that changed nothing: %s", jsv.MustStringify(run, 0))
				}
			case run == nil || idsIn(run, "applied") != "" || idsIn(run, "planned") != sample.plan || idsIn(run, "pendingReview")+idsIn(run, "manual") != "":
				t.Errorf("history %v", run)
			}
		})
	}
}

// The history names the lines as they were really edited, not as the scan proposed them.
func TestHistoryHoldsTheLinesReallyEdited(t *testing.T) {
	const existing, merged = "import { old, extra } from 'lib';", "import { old, extra, added } from 'lib';"
	root := project(t, map[string]string{"package.json": "{}", "a.ts": "// earlier user edit\n" + existing + "\nconst value = 1;\n"})
	_, stdout, err := checkerCase{checker: "sec", options: named("merge"), agent: true}.run(t, root,
		inFiles("a.ts", fixOf("merge", replace("a.ts", 1, "import { old } from 'lib';", "import { old, added } from 'lib';")))...)
	if err != nil {
		t.Fatal(err, stdout)
	}
	applied, _ := lastRun(t, root).Array("applied")
	changes, _ := applied[0].(*jsv.Object).Object("fix").Array("changes")
	expected := edit.Change{File: "a.ts", Line: 2, Before: existing, After: merged}
	if len(changes) != 1 || jsv.MustStringify(changes[0], 0) != jsv.MustStringify(expected.Object(), 0) {
		t.Errorf("recorded %s", jsv.MustStringify(changes, 0))
	}
}

// Answers at a terminal are remembered: what was declined is still open in the next session.
func TestHistoryKeepsWhatWasDeclined(t *testing.T) {
	root := project(t, map[string]string{"package.json": "{}", "a.ts": "one();\ntwo();\nthree();\n"})
	findings := inFiles("a.ts", fixOf("a", replace("a.ts", 1, "one();", "ONE();")), fixOf("b", replace("a.ts", 2, "two();", "TWO();")), fixOf("c", replace("a.ts", 3, "three();", "THREE();")))
	if code, stdout, err := (checkerCase{checker: "perf", options: unformatted, answers: "y\nn\nq\n", terminal: true, agent: true}).run(t, root, findings...); code != 0 || err != nil {
		t.Fatal(code, err, stdout)
	}
	run := lastRun(t, root)
	if run == nil || idsIn(run, "applied") != "a" || idsIn(run, "pendingReview") != "b,c" || idsIn(run, "failed") != "" {
		t.Errorf("history %v", run)
	}
	if text := textOf(t, root, "a.ts"); !slices.Equal(strings.Fields(text), []string{"ONE();", "two();", "three();"}) {
		t.Errorf("a.ts %q", text)
	}
}
