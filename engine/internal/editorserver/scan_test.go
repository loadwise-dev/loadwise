package editorserver

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type testSession struct {
	t        *testing.T
	root     string
	loop     *loop
	session  *scanSession
	finished chan struct{}
	runLog   string
	logged   []string
}

func newTestSession(t *testing.T, files map[string]string) *testSession {
	t.Helper()
	root, home := t.TempDir(), t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CACHE_HOME"} {
		t.Setenv(name, home)
	}
	writeFiles(t, root, files)
	made := &testSession{t: t, root: root, loop: newLoop(), finished: make(chan struct{}, 100), runLog: filepath.Join(home, "runs.log")}
	none := `{"findings":[]}`
	t.Setenv(fakeReportVariable, `{"performance":`+none+`,"reliability":`+none+`,"maintainability":`+none+`,"security":`+none+`,"accessibility":`+none+`}`)
	t.Setenv(runLogVariable, made.runLog)
	engine, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	go made.loop.run()
	made.loop.do(func() {
		made.session = newScanSession(made.loop, sessionOptions{
			root: root, name: "shop", defaultCli: filepath.Join(home, "loadwise.js"), engine: engine,
			settings:  func() settings { return mergedSettings() },
			log:       func(text string) { made.logged = append(made.logged, text) },
			logError:  func(text string) { t.Error(text) },
			onFailure: func(string, *configProblem) {}, onSuccess: func() {}, onConfigAccepted: func() {},
			onPolicyFiles: func([]string) {}, onReports: func() {},
			onStatus: func() {
				if !made.session.isScanning() {
					made.finished <- struct{}{}
				}
			},
		})
	})
	t.Cleanup(func() {
		var scan <-chan struct{}
		made.loop.do(func() { scan = made.session.dispose() })
		if scan != nil {
			<-scan
		}
		made.loop.stop()
	})
	return made
}

func (s *testSession) scan(options scheduleOptions) {
	s.t.Helper()
	s.loop.do(func() { s.session.schedule(options) })
	select {
	case <-s.finished:
	case <-time.After(time.Minute):
		s.t.Fatal("the scan did not finish")
	}
}

func (s *testSession) runs(command string) int {
	text, _ := os.ReadFile(s.runLog)
	count := 0
	for _, line := range strings.Split(string(text), "\n") {
		if strings.HasPrefix(line, command) {
			count++
		}
	}
	return count
}

func (s *testSession) probe() (probe *workspaceProbe) {
	s.loop.do(func() { probe = s.session.inputs })
	return probe
}

func (s *testSession) ran(id string) (found bool) {
	s.loop.do(func() {
		found = slices.ContainsFunc(s.logged, func(line string) bool { return strings.Contains(line, "/ "+id+" ") })
	})
	return found
}

func TestCreatedFilesUpdateTheProbeAndDeletedOnesWalkAgain(t *testing.T) {
	s := newTestSession(t, map[string]string{"README.md": "# notes\n"})
	s.scan(scheduleOptions{restart: true})
	first := s.probe()
	if first == nil || s.ran(secSource+"-polyglot") {
		t.Fatal("an empty folder runs no polyglot scan")
	}
	writeFiles(t, s.root, map[string]string{"node_modules/sample.py": "print(1)\n"})
	if err := os.Mkdir(filepath.Join(s.root, "directory.py"), 0o777); err != nil {
		t.Fatal(err)
	}
	s.scan(scheduleOptions{filesAddedOrRemoved: true, hasCreatedFiles: true, createdFiles: []string{
		filepath.Join(s.root, "node_modules", "sample.py"), filepath.Join(s.root, "directory.py")}})
	if s.ran(secSource + "-polyglot") {
		t.Error("only discoverable files enable scans")
	}
	created := filepath.Join(s.root, "src", "scripts", "sample.py")
	writeFiles(t, s.root, map[string]string{"src/scripts/sample.py": "print(1)\n"})
	s.scan(scheduleOptions{filesAddedOrRemoved: true, hasCreatedFiles: true, createdFiles: []string{created}})
	if s.probe() != first || !s.ran(secSource+"-polyglot") {
		t.Error("a created file is taken in without walking again")
	}
	s.loop.do(func() {
		for _, directory := range []string{filepath.Dir(created), filepath.Join(s.root, "src")} {
			if !s.session.hasInputDirectory(directory) {
				t.Errorf("%s holds an input", directory)
			}
		}
	})
	if err := os.Remove(created); err != nil {
		t.Fatal(err)
	}
	s.scan(scheduleOptions{filesAddedOrRemoved: true})
	if s.probe() == first {
		t.Error("a deleted file walks the tree again")
	}
}

func TestOnlyTheFirstSaveOfAnInputKindWalksTheTreeAgain(t *testing.T) {
	s := newTestSession(t, map[string]string{"orders.ts": "one();\n"})
	s.scan(scheduleOptions{restart: true})
	writeFiles(t, s.root, map[string]string{"orders.py": "print(42)\n"})
	save := scheduleOptions{savedSource: filepath.Join(s.root, "orders.py")}
	before := s.probe()
	s.scan(save)
	second := s.probe()
	if second == before || !s.ran(secSource+"-polyglot") {
		t.Fatal("the first Python save discovers its checker")
	}
	s.scan(save)
	if s.probe() != second {
		t.Error("a later save walked the tree again")
	}
}

// Cancel immediately after the loop checks for stale work, before the caller can launch the probe.
type cancelAfterSelectionCheck struct {
	context.Context
	cancel context.CancelFunc
}

func (ctx cancelAfterSelectionCheck) Err() error {
	err := ctx.Context.Err()
	ctx.cancel()
	return err
}

func TestCancelledSelectionReleasesOnlyItsOwnProbe(t *testing.T) {
	session := &scanSession{loop: newLoop(), disposed: t.Context()}
	go session.loop.run()
	t.Cleanup(session.loop.stop)
	for _, busy := range []bool{false, true} {
		session.loop.do(func() { session.readingSelection = busy })
		ctx, cancel := context.WithCancel(t.Context())
		_, ok := session.readSelection(cancelAfterSelectionCheck{ctx, cancel})
		cancel()
		if ok {
			t.Error("a cancelled selection returned a stamp")
		}
		session.loop.do(func() {
			if session.readingSelection != busy {
				t.Errorf("probe occupancy changed from %v to %v", busy, session.readingSelection)
			}
		})
	}
}

func TestStalledPolyglotSelectionDoesNotDelayScans(t *testing.T) {
	release := make(chan struct{})
	probes := make(chan struct{}, 10)
	original := selectionStampOf
	selectionStampOf = func(context.Context, string) (selectionStamp, bool) {
		probes <- struct{}{}
		<-release
		return selectionStamp{}, false
	}
	t.Cleanup(func() {
		close(release)
		selectionStampOf = original
	})
	s := newTestSession(t, map[string]string{"orders.ts": "one();\n", "queue.py": "print(1)\n"})
	s.scan(scheduleOptions{restart: true})
	polyglotRuns := func() int { return s.runs("perf-polyglot") + s.runs("sec-polyglot") + s.runs("rel-polyglot") }
	if s.runs("check") != 1 || polyglotRuns() != 3 {
		t.Fatalf("first scan: %d %d", s.runs("check"), polyglotRuns())
	}
	s.scan(scheduleOptions{})
	if polyglotRuns() != 6 || len(probes) != 1 {
		t.Errorf("second scan: %d polyglot runs, %d probes", polyglotRuns(), len(probes))
	}
}

func openServer(t *testing.T, root string) (*server, *recordedConnection, *folderState) {
	t.Helper()
	s, recorded := noticeServer()
	folder := &folderState{root: root, uri: fileURI(root), name: "shop", folderSettings: settingsLayer{}, byFile: map[string][]*publishedFinding{}}
	folder.dismissals = newDismissals(root, s.logError)
	folder.session = &scanSession{}
	s.folders = []*folderState{folder}
	return s, recorded, folder
}

func TestUnrelatedTabsRebuildNothing(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"tracked.ts": "one();\n", "extra.ts": ""})
	s, recorded, folder := openServer(t, root)
	folder.session.reportList = []*checkerReport{{perfSource, perfSource, []*finding{
		{raw: map[string]any{"file": "tracked.ts", "line": float64(1), "column": float64(1), "ruleId": "slow", "message": "Slow."}}}}}
	s.republish(folder)
	recorded.sent(t)
	built := folder.built[0]
	open := &openDocument{uri: fileURI(filepath.Join(root, "extra.ts")), version: 1}
	s.documents[open.uri] = open
	s.documentOpened(open)
	s.documentClosed(open.uri)
	if folder.built[0] != built {
		t.Error("the findings of other files were rebuilt")
	}
	for _, sent := range recorded.sent(t) {
		if sent["method"] == "textDocument/publishDiagnostics" {
			t.Errorf("published: %v", sent)
		}
	}
}

func TestOpenedFileIsReadFromDiskOnlyForAFinding(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"notes.txt": "An arbitrary tracked file.\n"})
	s, _, folder := openServer(t, root)
	filename := filepath.Join(root, "notes.txt")
	open := &openDocument{uri: fileURI(filename), version: 1, text: "An arbitrary tracked file.\n"}
	s.documents[open.uri] = open
	s.documentOpened(open)
	if _, pending := s.pendingDiskChecks[open.uri]; !pending {
		t.Fatal("opening a file without findings compared it with the disk")
	}
	folder.session.reportList = []*checkerReport{{secSource, secSource, []*finding{
		{raw: map[string]any{"file": "notes.txt", "line": float64(1), "column": float64(1), "ruleId": "committed-secret", "message": "Review."}}}}}
	s.republish(folder)
	if _, pending := s.pendingDiskChecks[open.uri]; pending {
		t.Error("a finding compares the buffer with the disk")
	}
	if document := s.documentFor(filename, filename); document.isDirty {
		t.Error("the unchanged buffer counts as saved")
	}
}
