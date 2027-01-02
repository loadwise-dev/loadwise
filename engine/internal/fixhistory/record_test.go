package fixhistory

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

// project is a throwaway project with its own history home.
func project(t *testing.T) (root, state string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, state = filepath.Join(base, "project"), filepath.Join(base, "state")
	write(t, filepath.Join(root, "package.json"), "{}")
	write(t, filepath.Join(root, "a.ts"), "after 😀\n")
	for _, name := range []string{"LOCALAPPDATA", "XDG_STATE_HOME"} {
		t.Setenv(name, state)
	}
	for _, name := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(name, filepath.Join(base, "home"))
	}
	t.Setenv("LOADWISE_AGENT", "0")
	return root, state
}

func write(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func object(t *testing.T, text string) *jsv.Object {
	t.Helper()
	value, err := jsv.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return value.(*jsv.Object)
}

func report(t *testing.T, root string) string {
	t.Helper()
	answer, err := Report(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	return jsv.MustStringify(answer, 0)
}

func finding(t *testing.T, id, file string) *jsv.Object {
	quoted := jsv.Quote(file)
	return object(t, `{"id":"`+id+`","ruleId":"r","file":`+quoted+`,"line":1,"message":"m","source":"secret",`+
		`"fix":{"safety":"safe","changes":[{"file":`+quoted+`,"text":"x"}]}}`)
}

func TestHistoryStaysOffUntilEnabledAndReceiptsLeaveSourceOut(t *testing.T) {
	root, state := project(t)
	var warnings bytes.Buffer
	result := BulkResult{Applied: []*jsv.Object{finding(t, "a", "a.ts")}}
	if id, err := RecordBulk(root, result, nil, nil, &warnings); id != "" || err != nil {
		t.Fatal(id, err)
	}
	if NewCheckerRun(root, root, "perf", &warnings) != nil {
		t.Fatal("history was on without an opt-in")
	}
	directory, err := Enable(root)
	if err != nil || !Within(state, directory) {
		t.Fatal(directory, err)
	}
	id, err := RecordBulk(root, result, nil, nil, &warnings)
	if err != nil || !runFile.MatchString(id+".json") {
		t.Fatal(id, err, warnings.String())
	}
	info, err := os.Stat(filepath.Join(directory, id+".json"))
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatal(info, err)
	}
	text := report(t, root)
	if strings.Contains(text, "secret") || !strings.Contains(text, `"applied":[{"id":"a","ruleId":"r","file":"a.ts","line":1,"message":"m","fix":{"safety":"safe","changes":`) {
		t.Fatal(text)
	}
}

func TestEditsOutsideTheProjectAreNotRecorded(t *testing.T) {
	root, _ := project(t)
	if _, err := Enable(root); err != nil {
		t.Fatal(err)
	}
	var warnings bytes.Buffer
	result := BulkResult{Applied: []*jsv.Object{finding(t, "a", "../other.ts")}}
	if id, err := RecordBulk(root, result, nil, nil, &warnings); id != "" || err != nil {
		t.Fatal(id, err)
	}
	if !strings.Contains(warnings.String(), "an edited file lies outside the initialized project") {
		t.Fatal(warnings.String())
	}
}

func TestCheckerRunSortsWhatItDidNotHandle(t *testing.T) {
	root, _ := project(t)
	t.Setenv("LOADWISE_AGENT", "1")
	run := NewCheckerRun(root, root, "perf", &bytes.Buffer{})
	collect := run.Begin()
	collect(object(t, `{"file":"a.ts","text":"edited"}`))
	run.Accept(finding(t, "a", "a.ts"))
	run.Finish([]any{"b"}, []any{object(t, `{"id":"c","reason":"x"}`)}, []*jsv.Object{
		finding(t, "a", "a.ts"), finding(t, "d", "a.ts"), object(t, `{"id":"e","ruleId":"r"}`),
	}, nil)
	text := report(t, root)
	for _, want := range []string{
		`"changes":[{"file":"a.ts","text":"edited"}]`, `"manual":[{"id":"e","checker":"perf"`,
		`"pendingReview":[{"id":"d","checker":"perf"`, `"alreadyApplied":[{"id":"b","checker":"perf"}]`,
		`"failed":[{"id":"c","reason":"x","checker":"perf"}]`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %s in %s", want, text)
		}
	}
}

func TestReversibleRunKeepsItsReceiptAndState(t *testing.T) {
	root, _ := project(t)
	before := "before 😁\n"
	updates := []FileUpdate{{File: filepath.Join(root, "a.ts"), Before: &before, After: "after 😀\n"}}
	result := BulkResult{Applied: []*jsv.Object{finding(t, "a", "a.ts")}}
	committed := ""
	id, err := RecordBulk(root, result, updates, func(runID string) error { committed = runID; return nil }, &bytes.Buffer{})
	if err != nil || committed != id {
		t.Fatal(id, committed, err)
	}
	if text := report(t, root); !strings.Contains(text, `"enabled":false`) || !strings.Contains(text, `"planned":[{"id":"a"`) ||
		!strings.Contains(text, `"reversalId":"`+id+`"`) || strings.Contains(text, "beforeHash") {
		t.Fatal(text)
	}
	err = WithReversalLock(root, id, func() error {
		undo, err := ReadReversal(root, id)
		if err != nil {
			return err
		}
		proof := jsv.MustStringify(undo.Proof, 0)
		if undo.State != "applying" || !strings.Contains(proof, `"edit":{"start":0,"end":8,"original":"before 😁","beforeHash":`) {
			t.Error(undo.State, proof)
		}
		stale, err := ReadReversal(root, id)
		if err != nil {
			return err
		}
		if err := undo.SetState("applied"); err != nil {
			return err
		}
		if undo.State != "applied" {
			t.Errorf("state after recording the apply: %q", undo.State)
		}
		if err := stale.Discard(); err == nil || !strings.Contains(err.Error(), "receipt changed") {
			t.Errorf("discarding a newer receipt: %v", err)
		}
		return undo.SetState("reversed")
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadReversal(root, id); err == nil || err.Error() != "This fix run has already been reversed." {
		t.Fatal(err)
	}
	if _, err := ReadReversal(root, "nope"); err == nil || !strings.HasPrefix(err.Error(), "Invalid fix run ID.") {
		t.Fatal(err)
	}
}

func TestFailedApplyCanBeDiscarded(t *testing.T) {
	root, _ := project(t)
	failure := errors.New("apply failed")
	updates := []FileUpdate{{File: filepath.Join(root, "new.ts"), After: "x"}}
	write(t, updates[0].File, "x")
	id, err := RecordBulk(root, BulkResult{Applied: []*jsv.Object{finding(t, "a", "a.ts")}}, updates,
		func(string) error { return failure }, &bytes.Buffer{})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	undo, err := ReadReversal(root, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := undo.Discard(); err != nil {
		t.Fatal(err)
	}
	if err := undo.Discard(); err != nil {
		t.Fatal("discarding a missing receipt", err)
	}
	if _, err := ReadReversal(root, id); err == nil {
		t.Fatal("the receipt is still there")
	}
}

func TestALiveOwnersLockKeepsOthersOut(t *testing.T) {
	root, _ := project(t)
	id, err := RecordBulk(root, BulkResult{Applied: []*jsv.Object{finding(t, "a", "a.ts")}}, []FileUpdate{}, nil, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	store, _, err := locateReversal(root, id)
	if err != nil {
		t.Fatal(err)
	}
	// The name an older TypeScript CLI publishes, with this live process as its owner.
	write(t, filepath.Join(store, id+".reversal-"+strconv.Itoa(os.Getpid())+"-00000000-0000-4000-8000-000000000000.lock"), "")
	if err := WithReversalLock(root, id, func() error { return nil }); err == nil ||
		!strings.HasPrefix(err.Error(), "Another Loadwise operation is already in progress.") {
		t.Fatal(err)
	}
}

func TestProofDoesNotSplitASurrogatePair(t *testing.T) {
	got := jsv.MustStringify(undoEdit("a😀b", "a😁b"), 0)
	if !strings.HasPrefix(got, `{"start":1,"end":3,"original":"😀",`) {
		t.Fatal(got)
	}
}
