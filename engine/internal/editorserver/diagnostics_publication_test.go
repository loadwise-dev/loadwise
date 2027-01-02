package editorserver

// test/editor/workspace-diagnostics.test.ts

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func report(source string, findings ...map[string]any) *checkerReport {
	made := &checkerReport{source, source, nil}
	for _, reported := range findings {
		made.findings = append(made.findings, &finding{raw: reported})
	}
	return made
}

func awaitAt(file string, line int) map[string]any {
	return reportedAt(file, line, 1, "await-in-loop", "Sequential await.")
}

// fixture is a server with one folder holding the files.
func fixture(t *testing.T, files map[string]string) (*server, *recordedConnection, *folderState) {
	t.Helper()
	root := t.TempDir()
	writeFiles(t, root, files)
	return openServer(t, root)
}

func showUnsaved(s *server, folder *folderState, name, text string, version int) *openDocument {
	filename := filepath.Join(folder.root, name)
	open := &openDocument{uri: fileURI(filename), version: version, text: text}
	s.documents[open.uri] = open
	s.openURIs[fileKey(filename)] = []string{open.uri}
	return open
}

func closeShown(s *server, open *openDocument) {
	filename, _ := filenameOf(open.uri)
	delete(s.documents, open.uri)
	delete(s.openURIs, fileKey(filename))
}

func fileNames(entries []*publishedFinding) []string {
	names := []string{}
	for _, entry := range entries {
		names = append(names, filepath.Base(entry.filename))
	}
	return names
}

func startingLines(entries []*publishedFinding) []int {
	lines := []int{}
	for _, entry := range entries {
		lines = append(lines, entry.diagnostic.Range.Start.Line)
	}
	return lines
}

func TestDocumentChangesAreAdvertisedAsIncremental(t *testing.T) {
	s, _ := noticeServer()
	if sync := s.serverCapabilities()["textDocumentSync"].(map[string]any); sync["change"] != 2 {
		t.Error(sync)
	}
}

func TestAnEditorReportKeepsTheEngineOccurrence(t *testing.T) {
	s, _, folder := fixture(t, map[string]string{"repeat.ts": "run();\nrun();"})
	occurrence := "2/2#" + strings.Repeat("a", 64)
	reported := awaitAt("repeat.ts", 2)
	reported["dismissalOccurrence"] = occurrence
	folder.session.reportList = []*checkerReport{report(perfSource, reported)}
	s.republish(folder)
	if got := folder.entries[0].anchor.dismissal.occurrence; got == nil || *got != occurrence {
		t.Error(got)
	}
}

func TestRepublishingReusesNestedStoresUntilAnExternalReload(t *testing.T) {
	s, _, folder := fixture(t, map[string]string{"src/repeat.ts": "run();"})
	folder.session.reportList = []*checkerReport{report(perfSource, awaitAt("src/repeat.ts", 1))}
	s.republish(folder)
	nested := s.dismissalStores()[1].store
	s.republishAll(false)
	if s.dismissalStores()[1].store != nested || len(folder.entries) != 1 {
		t.Fatal("the nested store was replaced")
	}
	writeFiles(t, folder.root, map[string]string{"src/.loadwise/dismissed.json": `[{"file":"repeat.ts","ruleId":"await-in-loop"}]`})
	if s.dismissalStoreFor(filepath.Join(folder.root, "src", ".loadwise", "dismissed.json")) != nested {
		t.Error("the file has another store")
	}
	s.republishAll(true)
	if len(folder.entries) != 0 {
		t.Error("the saved dismissal was not read", folder.entries)
	}
}

const repeatDismissed = `[{"file":"repeat.ts","ruleId":"await-in-loop"}]`

func TestRestoreAfterNestedStoreReload(t *testing.T) {
	server, _, folder := fixture(t, map[string]string{
		"src/repeat.ts": "run();", "src/.loadwise/dismissed.json": repeatDismissed,
	})
	folder.session.reportList = []*checkerReport{report(perfSource, awaitAt("src/repeat.ts", 1))}
	server.republish(folder)
	selection := server.allDismissed()
	if len(selection) != 1 || len(folder.entries) != 0 {
		t.Fatal("expected a hidden finding in the restore picker")
	}
	server.republishAll(true)
	go server.loop.run()
	t.Cleanup(server.loop.stop)
	server.restore(selection)
	if len(server.allDismissed()) != 0 || len(folder.entries) != 1 {
		t.Error("restoring the selection did not republish the finding from the reloaded store")
	}
}

// countDismissalReads replaces the watcher's read; each call runs after once it has read.
func countDismissalReads(t *testing.T, after func()) *int {
	t.Helper()
	count := new(int)
	original := readStoredDismissals
	t.Cleanup(func() { readStoredDismissals = original })
	readStoredDismissals = func(filename, root string) storedDismissals {
		stored := original(filename, root)
		*count++
		if after != nil {
			after()
		}
		return stored
	}
	return count
}

func stored(s *server, folder *folderState) (count int) {
	s.loop.do(func() { count = len(folder.dismissals.current) })
	return count
}

func TestDismissalNotificationsDebounceAndReloadBeforePublishing(t *testing.T) {
	s, _, folder := fixture(t, map[string]string{".loadwise/dismissed.json": "[]"})
	reads := countDismissalReads(t, nil)
	go s.loop.run()
	t.Cleanup(s.loop.stop)
	filename := filepath.Join(folder.root, ".loadwise", "dismissed.json")
	s.loop.do(func() {
		s.filesChanged([]fileEvent{{filename, fileCreated}, {filename, fileChanged}}, nil)
		s.filesChanged([]fileEvent{{filename, fileChanged}}, nil)
		if err := os.WriteFile(filename, []byte(repeatDismissed), 0o600); err != nil {
			t.Error(err)
		}
		if *reads != 0 {
			t.Error("read before the debounce ended")
		}
	})
	for deadline := time.Now().Add(20 * time.Second); stored(s, folder) == 0 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	s.loop.do(func() {
		if *reads != 1 || len(folder.dismissals.current) != 1 {
			t.Error("reads", *reads, len(folder.dismissals.current))
		}
		if err := os.Remove(filename); err != nil {
			t.Error(err)
		}
		s.filesChanged([]fileEvent{{filename, fileDeleted}}, nil)
		s.flushDismissals()
		if len(folder.dismissals.current) != 0 {
			t.Error("the flush did not read")
		}
	})
	time.Sleep(3 * dismissalDebounce)
	s.loop.do(func() {
		if *reads != 1 {
			t.Error("a flushed reload ran again", *reads)
		}
	})
}

func TestAnExplicitReloadBeatsAWatcherReadInFlight(t *testing.T) {
	s, _, folder := fixture(t, map[string]string{".loadwise/dismissed.json": "[]"})
	started, resume := make(chan struct{}), make(chan struct{})
	countDismissalReads(t, func() {
		close(started)
		<-resume
	})
	go s.loop.run()
	t.Cleanup(s.loop.stop)
	s.loop.do(func() {
		s.pendingStores = []*dismissals{folder.dismissals}
		s.reloadPending()
	})
	<-started
	s.loop.do(func() {
		writeFiles(t, folder.root, map[string]string{".loadwise/dismissed.json": repeatDismissed})
		folder.dismissals.reload()
	})
	close(resume)
	// The watcher's reload ends by clearing what it was asked to read.
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		pending := 0
		s.loop.do(func() { pending = len(s.pendingStores) })
		if pending == 0 {
			break
		}
	}
	if stored(s, folder) != 1 {
		t.Error("the stale read replaced the newer one")
	}
}

func TestRepeatedFindingsKeepTheirOwnOccurrences(t *testing.T) {
	s, _, folder := fixture(t, map[string]string{"repeat.ts": "run();\nrun();"})
	repeated := func(members map[string]any) *checkerReport {
		findings := []map[string]any{}
		for line := 1; line <= 2; line++ {
			made := awaitAt("repeat.ts", line)
			for name, value := range members {
				made[name] = value
			}
			findings = append(findings, made)
		}
		return report(perfSource, findings...)
	}
	// A protected rule has no dismissal identity.
	folder.session.reportList = []*checkerReport{repeated(map[string]any{"ruleId": "pg-transaction-on-pool"})}
	s.republish(folder)
	if len(folder.entries) != 2 || folder.entries[0].anchor.dismissal.occurrence != nil {
		t.Fatal(folder.entries)
	}
	folder.session.reportList = []*checkerReport{repeated(nil)}
	for range 2 {
		s.republish(folder)
		s.republishAll(false)
		s.republishDocument(filepath.Join(folder.root, "repeat.ts"))
		first, second := folder.entries[0].anchor.dismissal.occurrence, folder.entries[1].anchor.dismissal.occurrence
		if len(folder.entries) != 2 || first == nil || second == nil || *first == *second {
			t.Fatal(first, second)
		}
	}
}

func TestRepeatedFindingsSurviveADeeplyNestedOperatorChain(t *testing.T) {
	source := "const total = " + strings.Repeat("value + ", 8000) + "1;\nrun();\nrun();"
	s, _, folder := fixture(t, map[string]string{"deep.ts": source})
	folder.session.reportList = []*checkerReport{report(perfSource, awaitAt("deep.ts", 2), awaitAt("deep.ts", 3))}
	s.republish(folder)
	if len(folder.entries) != 2 || *folder.entries[0].anchor.dismissal.occurrence == *folder.entries[1].anchor.dismissal.occurrence {
		t.Error(folder.entries)
	}
}

func TestADeletedFileLosesItsDiagnosticsOnCloseAndDatabaseFindingsStay(t *testing.T) {
	s, _, folder := fixture(t, map[string]string{"a.ts": "load();"})
	filename := filepath.Join(folder.root, "a.ts")
	folder.session.reportList = []*checkerReport{report(perfSource, awaitAt("a.ts", 1)),
		report("loadwise db", map[string]any{"target": "orders", "ruleId": "index", "message": "Missing index."})}
	open := showUnsaved(s, folder, "a.ts", "load();", 1)
	s.savedVersions[open.uri] = open.version
	if err := os.Remove(filename); err != nil {
		t.Fatal(err)
	}
	s.republish(folder)
	if len(s.entriesFor(open.uri)) != 1 {
		t.Fatal("the open buffer keeps its finding")
	}
	closeShown(s, open)
	s.republishDocument(filename)
	if len(s.entriesFor(open.uri)) != 0 || !slices.Equal(fileNames(folder.entries), []string{"package.json"}) {
		t.Error(fileNames(folder.entries))
	}
}

func TestANewReportRebuildsOnlyThatReport(t *testing.T) {
	s, _, folder := fixture(t, map[string]string{"a.ts": "one();\n", "b.ts": "two();\n"})
	first, second := report(perfSource, awaitAt("a.ts", 1)), report(maintainabilitySource, awaitAt("b.ts", 1))
	folder.session.reportList = []*checkerReport{first, second}
	s.republish(folder)
	kept, replaced := folder.entries[0], folder.entries[1]
	folder.session.reportList = []*checkerReport{first, report(maintainabilitySource, awaitAt("b.ts", 1))}
	s.republish(folder)
	if folder.entries[0] != kept || folder.entries[1] == replaced || !slices.Equal(fileNames(folder.entries), []string{"a.ts", "b.ts"}) {
		t.Error("the cached report was rebuilt, or the new one was not")
	}
	folder.session.reportList = folder.session.reportList[1:]
	s.republish(folder)
	if !slices.Equal(fileNames(folder.entries), []string{"b.ts"}) {
		t.Error(fileNames(folder.entries))
	}
}

func TestANewReportAlsoRebuildsOtherReportsInOpenFiles(t *testing.T) {
	s, _, folder := fixture(t, map[string]string{"a.ts": "one();\n", "b.ts": "two();\n", "c.ts": "three();\n"})
	first := report(perfSource, awaitAt("a.ts", 1), awaitAt("c.ts", 1))
	folder.session.reportList = []*checkerReport{first, report(maintainabilitySource, awaitAt("b.ts", 1))}
	s.republish(folder)
	uri := fileURI(filepath.Join(folder.root, "a.ts"))
	if got := startingLines(s.entriesFor(uri)); !slices.Equal(got, []int{0}) {
		t.Fatal(got)
	}
	untouched := folder.entries[1]
	showUnsaved(s, folder, "a.ts", "// unsaved\none();\n", 2)
	folder.session.reportList = []*checkerReport{first, report(maintainabilitySource, awaitAt("b.ts", 1))}
	s.republish(folder)
	if len(folder.entries) != 3 || !slices.Contains(folder.entries, untouched) || !slices.Equal(startingLines(s.entriesFor(uri)), []int{1}) {
		t.Error(fileNames(folder.entries), startingLines(s.entriesFor(uri)))
	}
}

func TestUnrelatedTabsKeepCachedFindingsAndRelatedLocationsFollowBuffers(t *testing.T) {
	s, _, folder := fixture(t, map[string]string{"a.ts": "one();\n", "b.ts": "two();\n", "c.ts": "three();\n"})
	first := awaitAt("a.ts", 1)
	first["related"] = []any{map[string]any{"file": "b.ts", "line": float64(1), "column": float64(1)}}
	folder.session.reportList = []*checkerReport{report(maintainabilitySource, first), report(perfSource, awaitAt("a.ts", 1)),
		report(secSource, awaitAt("c.ts", 1))}
	s.republish(folder)
	before := slices.Clone(folder.entries)
	s.republishDocument(filepath.Join(folder.root, "extra.ts"))
	if !slices.Equal(folder.entries, before) {
		t.Error("an unrelated file rebuilt findings")
	}
	source, related := filepath.Join(folder.root, "a.ts"), filepath.Join(folder.root, "b.ts")
	relatedLine := func() int {
		return (*s.entriesFor(fileURI(source))[0].diagnostic.RelatedInformation)[0].Location.Range.Start.Line
	}
	if relatedLine() != 0 {
		t.Fatal(relatedLine())
	}
	showUnsaved(s, folder, "a.ts", "// unsaved\none();\n", 1)
	opened := showUnsaved(s, folder, "b.ts", "// unsaved\ntwo();\n", 1)
	s.republishDocument(related)
	// The client replaces all diagnostics of the source file at once.
	if relatedLine() != 1 || !slices.Equal(startingLines(s.entriesFor(fileURI(source))), []int{1, 1}) {
		t.Error(relatedLine(), startingLines(s.entriesFor(fileURI(source))))
	}
	closeShown(s, opened)
	s.republishDocument(related)
	if relatedLine() != 0 {
		t.Error(relatedLine())
	}
}

type flakyWriter struct{ failing bool }

func (w *flakyWriter) Write(chunk []byte) (int, error) {
	if w.failing {
		return 0, errors.New("delivery failed")
	}
	return len(chunk), nil
}

func TestFailedPublicationsAndClearsRetryThenStaySent(t *testing.T) {
	s, _, folder := fixture(t, map[string]string{"a.ts": "one();\n"})
	uri := fileURI(filepath.Join(folder.root, "a.ts"))
	sent := []bool{}
	// A failed write ends a connection's writer, so each attempt gets its own.
	publishRetryAndRefresh := func() {
		for _, failing := range []bool{true, false, false} {
			s.connection = newConnection(&flakyWriter{failing})
			s.republish(folder)
			state, known := s.published[uri]
			sent = append(sent, known && state.sent)
		}
	}
	folder.session.reportList = []*checkerReport{report(perfSource, awaitAt("a.ts", 1))}
	publishRetryAndRefresh()
	folder.session.reportList = nil
	publishRetryAndRefresh()
	// Published: failed, then sent, then unchanged. Cleared: failed and kept, then sent and forgotten.
	if want := []bool{false, true, true, false, false, false}; !slices.Equal(sent, want) {
		t.Error(sent)
	}
}

// publishedURIs follows what the editor was told: the URIs that have diagnostics.
func publishedURIs(t *testing.T, recorded *recordedConnection, shown map[string]bool) []string {
	t.Helper()
	for _, sent := range recorded.sent(t) {
		if sent["method"] != "textDocument/publishDiagnostics" {
			continue
		}
		params := sent["params"].(map[string]any)
		uri := params["uri"].(string)
		if len(params["diagnostics"].([]any)) > 0 {
			shown[uri] = true
		} else {
			delete(shown, uri)
		}
	}
	uris := []string{}
	for uri := range shown {
		uris = append(uris, uri)
	}
	return uris
}

func TestAConfigErrorFollowsTheEditorsURIWithoutAnyReport(t *testing.T) {
	s, recorded, folder := fixture(t, map[string]string{"loadwise.config.json": "{"})
	file := filepath.Join(folder.root, "loadwise.config.json")
	diskURI := fileURI(file)
	editorURI := strings.Replace(diskURI, "loadwise.config.json", "%6Coadwise.config.json", 1)
	folder.problem = &configProblem{file: file, message: "Invalid JSON", line: 1, column: 1}
	shown := map[string]bool{}
	expect := func(uri string) {
		t.Helper()
		if got := publishedURIs(t, recorded, shown); !slices.Equal(got, []string{uri}) {
			t.Error(got, "want", uri)
		}
	}
	s.republish(folder)
	expect(diskURI)
	s.openURIs[fileKey(file)] = []string{editorURI}
	s.republishDocument(file)
	expect(editorURI)
	delete(s.openURIs, fileKey(file))
	s.republishDocument(file)
	expect(diskURI)
}

func TestAFileRequestReadsOnlyItsOwnDiagnostics(t *testing.T) {
	s, _, folder := fixture(t, map[string]string{"a.ts": "one();\n", "b.ts": "two();\n"})
	folder.session.reportList = []*checkerReport{report(perfSource, awaitAt("a.ts", 1)), report(maintainabilitySource, awaitAt("b.ts", 1))}
	s.republish(folder)
	all := folder.entries
	folder.entries = nil
	found := s.entriesFor(fileURI(filepath.Join(folder.root, "a.ts")))
	folder.entries = all
	if len(found) != 1 || found[0].diagnostic.Source != perfSource {
		t.Error(found)
	}
	writeFiles(t, folder.root, map[string]string{"a.ts": "changed();\n"})
	s.republishDocument(filepath.Join(folder.root, "a.ts"))
	other := s.entriesFor(fileURI(filepath.Join(folder.root, "b.ts")))
	if len(other) != 1 || other[0].diagnostic.Source != maintainabilitySource {
		t.Error(other)
	}
}
