package editorserver

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// The checks that keep the editor from writing the wrong file, or writing it wrongly.

func TestFixesNeverWriteThroughALinkOutOfTheFolder(t *testing.T) {
	base := t.TempDir()
	root, outside := filepath.Join(base, "shop"), filepath.Join(base, "outside")
	writeFiles(t, base, map[string]string{"shop/orders.ts": "one();\n", "shop/src/orders.ts": "one();\n", "outside/orders.ts": "one();\n"})
	disk := func(filename string) *editorDocument { return readDiskDocument(filename, maxEditorDocumentBytes) }

	junction(t, filepath.Join(root, "away"), outside)
	published := publish(t, root, disk, fixFinding("orders.ts", 1, "one();", "ONE();", false),
		fixFinding("away/orders.ts", 1, "one();", "ONE();", false), fixFinding("away/new/created.sql", 1, "", "x", true))
	if len(published) != 3 || published[0].anchor.fix == nil || published[1].anchor.fix != nil || published[2].anchor.fix != nil {
		t.Fatalf("only the fix inside the folder is offered: %+v", published)
	}

	link := filepath.Join(root, "linked")
	junction(t, link, filepath.Join(root, "src"))
	report := []map[string]any{fixFinding("linked/orders.ts", 1, "one();", "ONE();", false),
		fixFinding("linked/new/created.ts", 1, "", "ONE();", true), fixFinding("orders.ts", 1, "one();", "ONE();", false)}
	published = publish(t, root, disk, report...)
	initial, created, safe := published[0].anchor.fix, published[1].anchor.fix, published[2].anchor.fix
	if initial == nil || created == nil || safe == nil {
		t.Fatal("links that stay inside keep their fixes")
	}
	workspace := diskWorkspace(root)
	prepared, problem := fixEditOf(initial, workspace, -1)
	if problem != "" || targetError(prepared, workspace) != "" {
		t.Fatal(problem)
	}
	// An open buffer is edited under the address the editor opened, not under the file the link leads to.
	linked, version := filepath.Join(link, "orders.ts"), 7
	open := documentOf(linked, "one();\n", version, false)
	buffered, problem := fixEditOf(initial, openBuffer(root, open), -1)
	if changes := changesOf(buffered); len(changes) != 1 || *changes[0].TextDocument.Version != version || changes[0].TextDocument.URI != fileURI(linked) {
		t.Errorf("an open linked file: %q %+v", problem, changes)
	}
	if _, applied, _, _ := fixAllEdit([]*workspaceFix{initial, created}, workspace); applied != 2 {
		t.Errorf("before the link moves fix all applied %d", applied)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	junction(t, link, outside)
	params := &codeActionParams{Range: published[0].diagnostic.Range}
	params.Context.Only = &[]string{quickFixKind, fixAllKind}
	offered := codeActions(published[:1], params, workspace, root)
	if !slices.ContainsFunc(offered, func(action codeAction) bool {
		return action.Disabled != nil && strings.Contains(action.Disabled.Reason, "outside the workspace")
	}) || slices.ContainsFunc(offered, func(action codeAction) bool { return action.Edit != nil || action.Kind == fixAllKind }) {
		t.Errorf("actions after the link moved: %+v", offered)
	}
	if got := targetError(prepared, workspace); !strings.Contains(got, "target changed") {
		t.Errorf("a planned edit: %q", got)
	}
	if _, problem := fixEditOf(initial, workspace, -1); !strings.Contains(problem, "outside the workspace") {
		t.Errorf("a cached fix: %q", problem)
	}
	if _, problem := fixEditOf(created, workspace, -1); !strings.Contains(problem, "outside the workspace") {
		t.Errorf("a cached new file: %q", problem)
	}
	bulk, applied, _, _ := fixAllEdit([]*workspaceFix{safe, initial}, workspace)
	if applied != 0 || bulk.edit.DocumentChanges != nil && len(*bulk.edit.DocumentChanges) != 0 {
		t.Errorf("fix all applied %d", applied)
	}
}

func TestFixTouchingTheSameLinesTwiceIsRefused(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"orders.ts": "one();\ntwo();\n"})
	made := change{File: "orders.ts", Filename: filepath.Join(root, "orders.ts"), Line: 1, Before: "one();", After: "ONE();"}
	other := made
	other.After = "UNO();"
	fix := &workspaceFix{Changes: []change{made, other}}
	if _, problem := fixEditOf(fix, diskWorkspace(root), -1); !strings.Contains(problem, "same lines twice") {
		t.Errorf("%q", problem)
	}
	if _, applied, _, _ := fixAllEdit([]*workspaceFix{fix}, diskWorkspace(root)); applied != 0 {
		t.Error("fix all applied it")
	}
}

func TestDirtyBuffersRejectAmbiguousOrChangedLines(t *testing.T) {
	const target = "save();"
	for index, test := range []struct {
		saved        []string
		line         int
		live         []string
		expectedLine int
	}{
		// Inserting a second copy after the target can make the suffix line up with the new copy.
		{[]string{"start();", target, "end();"}, 2, []string{"changed();", target, target, "end();"}, 0},
		// Deleting the first copy can leave the second at the original row in the common prefix.
		{[]string{target, target, "end();"}, 1, []string{target, "changed();"}, 0},
		{[]string{"start();", target, "end();"}, 2, []string{"log();", "log();", target, "end();"}, 3},
		{[]string{target, "end();"}, 1, []string{target, "log();", "log();"}, 1},
		{[]string{target, "start();", target}, 3, []string{target, "changed();", target}, 3},
		// The flagged line changed, although an identical line exists nearby.
		{[]string{"a(item);", target, "b();", target}, 2, []string{"a(item);", "queue(item);", "b();", target}, 0},
	} {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{"orders.ts": strings.Join(test.saved, "\n")})
		filename := filepath.Join(root, "orders.ts")
		fix := &workspaceFix{Changes: []change{{File: "orders.ts", Filename: filename, Line: test.line, Before: target, After: "batch();"}}}
		version := 2
		dirty := newDocument(filename, strings.Join(test.live, "\n"), "typescript", &version, true)
		workspace := diskWorkspace(root)
		workspace.documentFor = func(string, string) *editorDocument { return dirty }
		planned, problem := fixEditOf(fix, workspace, -1)
		_, applied, _, _ := fixAllEdit([]*workspaceFix{fix}, workspace)
		if test.expectedLine == 0 {
			if !strings.Contains(problem, "changed since the last scan") || applied != 0 {
				t.Errorf("%d: %q, fix all applied %d", index, problem, applied)
			}
			continue
		}
		if problem != "" || applied != 1 {
			t.Errorf("%d: %q, fix all applied %d", index, problem, applied)
			continue
		}
		encoded, err := jsonMarshal(planned.edit)
		if err != nil || !strings.Contains(string(encoded), `"start":{"line":`+jsonNumber(test.expectedLine-1)+",") {
			t.Errorf("%d: %s", index, encoded)
		}
	}
}

func TestUnreadableDismissalsAreNeverOverwritten(t *testing.T) {
	oversized := `{"file":"a.ts","ruleId":"x","lineText":"` + strings.Repeat("a", 1000) + `"}`
	for _, test := range []struct{ name, content, reported string }{
		{"does not parse", `[{"file": "a.ts", "ruleId": "x"},`, "cannot be read"},
		{"a malformed entry", `[{"file":"a.ts","ruleId":"x"},{"file":"a.ts","ruleId":"y","lineText":false}]`, "dismissed.json"},
		{"larger than the limit", "[" + strings.Repeat(oversized+",", 4999) + oversized + "]", "larger than 4 MB"},
	} {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{".loadwise/dismissed.json": test.content})
		var problems []string
		store := newDismissals(root, func(text string) { problems = append(problems, text) })
		entry := dismissalEntry{file: filepath.Join(root, "a.ts"), ruleID: "x"}
		if !strings.Contains(strings.Join(problems, "\n"), test.reported) || store.has(entry) {
			t.Errorf("%s: %q, active %v", test.name, problems, store.has(entry))
		}
		if _, err := store.write(addDismissal(entry)); err == nil || !strings.Contains(err.Error(), "left unchanged") {
			t.Errorf("%s: %v", test.name, err)
		}
		if kept, err := os.ReadFile(filepath.Join(root, ".loadwise", "dismissed.json")); err != nil || string(kept) != test.content {
			t.Errorf("%s: the file changed: %v", test.name, err)
		}
	}
}

func TestDismissalsSavedWithAByteOrderMarkAreRead(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{".loadwise/dismissed.json": byteOrderMark + `[{"file":"slow.ts","ruleId":"r"}]`})
	store := newDismissals(root, func(text string) { t.Error(text) })
	if !store.has(dismissalEntry{file: filepath.Join(root, "slow.ts"), ruleID: "r"}) {
		t.Error("the decision is not active")
	}
}

func TestAFixPlannedWhileItsDirectoryLinkChangesIsDiscarded(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	source, link := filepath.Join(root, "src"), filepath.Join(root, "linked")
	writeFiles(t, base, map[string]string{"project/src/orders.ts": "one();\n", "other/orders.ts": "one();\n",
		"project/alternate/orders.ts": "one();\n"})
	fix := singleFix(filepath.Join(link, "orders.ts"), 1, "one();", "ONE();")
	fix.Changes[0].File = "linked/orders.ts"
	relink := func(target string) {
		if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		junction(t, link, target)
	}
	for _, destination := range []string{filepath.Join(base, "other"), filepath.Join(root, "alternate")} {
		workspace := diskWorkspace(root)
		workspace.documentFor = func(_, diskFile string) *editorDocument {
			relink(destination)
			return diskDocument(diskFile)
		}
		relink(source)
		if planned, problem := fixEditOf(fix, workspace, -1); planned != nil || !strings.Contains(problem, "target changed") {
			t.Errorf("%s: %q", destination, problem)
		}
		relink(source)
		bulk, applied, _, _ := fixAllEdit([]*workspaceFix{fix}, workspace)
		if applied != 0 || len(changesOf(bulk)) != 0 {
			t.Errorf("%s: fix all applied %d", destination, applied)
		}
	}
}

func TestASnapshotCannotReadThroughALinkOutOfTheFolder(t *testing.T) {
	base := t.TempDir()
	root, other := filepath.Join(base, "root"), filepath.Join(base, "other")
	writeFiles(t, base, map[string]string{"root/main.ts": "one();", "other/other.ts": "test"})
	junction(t, filepath.Join(root, "link"), other)
	workspace, reads := diskWorkspace(root), 0
	workspace.snapshotText = func(string, int, string) (string, bool) {
		reads++
		return "test", true
	}
	fix := singleFix(filepath.Join(root, "main.ts"), 1, "one();", "two();")
	fix.SourceSnapshot = &sourceSnapshot{Files: []string{filepath.Join(root, "link", "other.ts")}, Hash: strings.Repeat("0", 64)}
	if _, applied, _, _ := fixAllEdit([]*workspaceFix{fix}, workspace); applied != 0 || reads != 0 {
		t.Errorf("applied %d after %d reads", applied, reads)
	}
}

func storedRules(store *dismissals) []string {
	store.reload()
	rules := []string{}
	for _, entry := range store.current {
		rules = append(rules, entry.ruleID)
	}
	slices.Sort(rules)
	return rules
}

func TestDismissalsWaitOutContentionAndReclaimADeadWriter(t *testing.T) {
	root := t.TempDir()
	store := newDismissals(root, func(text string) { t.Error(text) })
	entry := func(rule string) dismissalEntry {
		return dismissalEntry{file: filepath.Join(root, "a.ts"), ruleID: rule}
	}
	writeFiles(t, root, map[string]string{".loadwise/keep": ""})
	claim := func(pid int) string {
		return storedPath(root) + ".reversal-" + strconv.Itoa(pid) + "-12345678-1234-4234-8234-123456789012.lock"
	}
	active := claim(os.Getpid())
	writeFiles(t, root, map[string]string{".loadwise/" + filepath.Base(active): ""})
	released := make(chan error, 1)
	go func() {
		time.Sleep(5 * time.Millisecond)
		err := os.WriteFile(storedPath(root), []byte(`[{"file":"a.ts","ruleId":"first"}]`), 0o666)
		released <- errors.Join(err, os.Remove(active))
	}()
	decide(t, store, addDismissal(entry("second")))
	if err := <-released; err != nil {
		t.Fatal(err)
	}
	if got := storedRules(store); !slices.Equal(got, []string{"first", "second"}) {
		t.Errorf("an edit made while waiting: %v", got)
	}

	exited := exec.Command("cmd", "/c", "exit")
	if err := exited.Run(); err != nil {
		t.Fatal(err)
	}
	abandoned := claim(exited.Process.Pid)
	writeFiles(t, root, map[string]string{".loadwise/" + filepath.Base(abandoned): ""})
	decide(t, store, addDismissal(entry("third")))
	if exists(abandoned) {
		t.Error("the claim of a dead writer remains")
	}

	legacy := storedPath(root) + ".lock"
	writeFiles(t, root, map[string]string{".loadwise/dismissed.json.lock": ""})
	if _, err := store.write(addDismissal(entry("fourth"))); err == nil || !strings.Contains(err.Error(), "old dismissal lock") {
		t.Errorf("an old lock: %v", err)
	}
	if got := storedRules(store); !exists(legacy) || len(got) != 3 {
		t.Errorf("an old lock is left in place: %v", got)
	}
}

func TestASecondDismissalWriterCannotWriteWhileOneHoldsTheFile(t *testing.T) {
	root := t.TempDir()
	entry := func(rule string) dismissalEntry {
		return dismissalEntry{file: filepath.Join(root, "a.ts"), ruleID: rule}
	}
	store, other := newDismissals(root, func(text string) { t.Error(text) }), newDismissals(root, func(text string) { t.Error(text) })
	decide(t, store, addDismissal(entry("original")))
	for _, operation := range []struct {
		name      string
		transform func([]dismissalEntry) []dismissalEntry
	}{{"add", addDismissal(entry("concurrent"))}, {"remove", removeDismissals([]dismissalEntry{entry("original")})}} {
		add := addDismissal(entry(operation.name))
		var overlapping error
		decide(t, store, func(entries []dismissalEntry) []dismissalEntry {
			_, overlapping = other.write(operation.transform)
			return add(entries)
		})
		if overlapping == nil || !strings.Contains(overlapping.Error(), "Retry after the other editor finishes") {
			t.Errorf("%s: %v", operation.name, overlapping)
		}
		decide(t, other, operation.transform)
	}
	if got := storedRules(store); !slices.Equal(got, []string{"add", "concurrent", "remove"}) {
		t.Errorf("%v", got)
	}
}

func TestABusyDismissalRenameIsRetriedOnTheLatestEntries(t *testing.T) {
	const sharingViolation = syscall.Errno(32)
	root := t.TempDir()
	store := newDismissals(root, func(text string) { t.Error(text) })
	rename := fixwrite.Rename
	t.Cleanup(func() { fixwrite.Rename = rename })
	attempts := 0
	fixwrite.Rename = func(from, to string) error {
		if filepath.Base(to) == "dismissed.json" {
			if attempts++; attempts == 1 {
				// Another writer publishes while this one waits.
				if err := os.WriteFile(to, []byte(`[{"file":"a.ts","ruleId":"first"}]`), 0o666); err != nil {
					t.Error(err)
				}
				return &os.LinkError{Op: "rename", Old: from, New: to, Err: sharingViolation}
			}
		}
		return rename(from, to)
	}
	decide(t, store, addDismissal(dismissalEntry{file: filepath.Join(root, "a.ts"), ruleID: "second"}))
	if got := storedRules(store); attempts != 2 || !slices.Equal(got, []string{"first", "second"}) {
		t.Errorf("%d attempts: %v", attempts, got)
	}
	if left, err := os.ReadDir(filepath.Join(root, ".loadwise")); err != nil || len(left) != 1 {
		t.Errorf("temporary files remain: %v %v", left, err)
	}
}

func TestADismissalFileThatGrowsDuringTheReadIsRejected(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{".loadwise/dismissed.json": "[]"})
	stat := dismissalStat
	t.Cleanup(func() { dismissalStat = stat })
	dismissalStat = func(file *os.File) (os.FileInfo, error) {
		info, err := stat(file)
		writeFiles(t, root, map[string]string{".loadwise/dismissed.json": "[]" + strings.Repeat(" ", maxDismissalBytes)})
		return info, err
	}
	if read := readDismissalFile(storedPath(root), root); !strings.Contains(read.problem, "larger than 4 MB") {
		t.Errorf("%q", read.problem)
	}
}
