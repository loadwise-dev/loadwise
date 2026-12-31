package editorserver

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// What the editor publishes, offers and writes for the files of a workspace.

func diskWorkspace(root string) *fixWorkspace {
	return &fixWorkspace{
		fixer:       editFixer{},
		rootFor:     func(string) string { return root },
		documentFor: func(_, diskFile string) *editorDocument { return diskDocument(diskFile) },
		snapshotText: func(_ string, maximumBytes int, diskFile string) (string, bool) {
			text, ok, _, err := readBoundedText(diskFile, maximumBytes)
			return text, ok && err == nil
		},
		uriFor:                  fileURI,
		supportsDocumentChanges: true,
		canCreateFiles:          true,
	}
}

func diskDocument(filename string) *editorDocument {
	return readDiskDocument(filename, maxEditorDocumentBytes)
}

// openBuffer is a workspace whose every file shows document.
func openBuffer(root string, document *editorDocument) *fixWorkspace {
	workspace := diskWorkspace(root)
	workspace.documentFor = func(string, string) *editorDocument { return document }
	return workspace
}

func documentOf(filename, text string, version int, dirty bool) *editorDocument {
	return newDocument(filename, text, "", &version, dirty)
}

// reportOf keeps the findings of one report, so publishing it again remembers where its sites were first read.
func reportOf(t *testing.T, root string, isDismissed func(dismissalEntry) bool, raw ...map[string]any) func(documentFor func(string) *editorDocument) []*publishedFinding {
	t.Helper()
	findings := make([]*finding, len(raw))
	for index, reported := range raw {
		findings[index] = &finding{raw: reported}
	}
	return func(documentFor func(string) *editorDocument) []*publishedFinding {
		made := &publisher{root: root, source: perfSource, logError: func(text string) { t.Log(text) },
			isDismissed: isDismissed, severityFor: func(string) string { return "default" },
			documentFor: documentFor, savedDocumentFor: diskDocument, uriFor: fileURI}
		return made.build(findings)
	}
}

func publishWith(t *testing.T, root string, documentFor func(string) *editorDocument, isDismissed func(dismissalEntry) bool, raw ...map[string]any) []*publishedFinding {
	t.Helper()
	return reportOf(t, root, isDismissed, raw...)(documentFor)
}

func notDismissed(dismissalEntry) bool { return false }

func publish(t *testing.T, root string, documentFor func(string) *editorDocument, raw ...map[string]any) []*publishedFinding {
	t.Helper()
	return publishWith(t, root, documentFor, notDismissed, raw...)
}

func showing(document *editorDocument) func(string) *editorDocument {
	return func(string) *editorDocument { return document }
}

func reportAt(file string, line, column int, ruleID string) map[string]any {
	return map[string]any{"file": file, "line": float64(line), "column": float64(column), "ruleId": ruleID, "message": "Repeated."}
}

func fixFinding(file string, line int, before, after string, create bool) map[string]any {
	change := map[string]any{"file": file, "line": float64(line), "before": before, "after": after}
	if create {
		change["create"] = true
	}
	return map[string]any{"file": "orders.ts", "line": float64(line), "column": float64(1), "ruleId": "array-repeated-membership",
		"message": "Slow.", "fix": map[string]any{"changes": []any{change}}}
}

func singleFix(filename string, line int, before, after string) *workspaceFix {
	return &workspaceFix{Changes: []change{{File: filepath.Base(filename), Filename: filename, Line: line, Before: before, After: after}}}
}

func startLines(entries []*publishedFinding) []int {
	lines := []int{}
	for _, entry := range entries {
		lines = append(lines, entry.diagnostic.Range.Start.Line)
	}
	return lines
}

func reportedLines(entries []*publishedFinding) []int {
	lines := []int{}
	for _, entry := range entries {
		lines = append(lines, entry.anchor.line)
	}
	return lines
}

func changesOf(planned *fixEdit) []*documentChange {
	if planned == nil || planned.edit.DocumentChanges == nil {
		return nil
	}
	return *planned.edit.DocumentChanges
}

func encodedEdit(t *testing.T, planned *fixEdit) string {
	t.Helper()
	encoded, err := jsonMarshal(planned.edit)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func hovers(document *editorDocument, entries []*publishedFinding, line, character int, root string) (textRange, bool) {
	_, at, found := hoverFor(document, entries, position{line, character}, root)
	return at, found
}

func refusedAsStale(t *testing.T, fix *workspaceFix, workspace *fixWorkspace, name string) {
	t.Helper()
	_, problem := fixEditOf(fix, workspace, -1)
	if _, applied, _, _ := fixAllEdit([]*workspaceFix{fix}, workspace); applied != 0 || !strings.Contains(problem, "changed since the last scan") {
		t.Errorf("%s: %q, fix all applied %d", name, problem, applied)
	}
}

func TestEditorURIsAndTheByteCapOfOpenAndSavedText(t *testing.T) {
	root := t.TempDir()
	filename := filepath.Join(root, "orders.ts")
	writeFiles(t, root, map[string]string{"orders.ts": "é"})
	address := strings.TrimPrefix(fileURI(filename), "file:")
	if got, ok := filenameOf("FiLe:" + address); !ok || got != filename {
		t.Errorf("scheme casing: %q %v", got, ok)
	}
	if got, ok := filenameOf("other:" + address); ok {
		t.Errorf("another scheme: %q", got)
	}
	open := &server{openURIs: map[string][]string{fileKey(filename): {"a"}}, documents: map[string]*openDocument{"a": {text: "é"}}}
	for name, served := range map[string]*server{"open": open, "saved": {}} {
		if _, ok := served.snapshotText(filename, 1, filename); ok {
			t.Errorf("%s: two bytes passed a cap of one", name)
		}
		if text, ok := served.snapshotText(filename, 2, filename); !ok || text != "é" {
			t.Errorf("%s: %q %v", name, text, ok)
		}
	}
}

func TestAReportSnapshotOfALargeDirtySourceBelongsToItsWorkspace(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "pkg")
	text := "one();\n//" + strings.Repeat("a", 5*1024*1024)
	writeFiles(t, root, map[string]string{"orders.ts": text, "pkg/keep": ""})
	filename := filepath.Join(root, "orders.ts")
	report := reportAt("orders.ts", 1, 1, "array-repeated-membership")
	reported := reportOf(t, root, notDismissed, report)
	entries := reported(showing(documentOf(filename, text, 1, false)))
	dirty := documentOf(filename, "// header\n"+text, 2, true)
	if _, found := hovers(dirty, entries, 1, 1, root); !found {
		t.Error("no hover on the shifted line")
	}
	if _, found := hovers(dirty, entries, 1, 1, nested); found {
		t.Error("a hover from another workspace")
	}

	afterSave := documentOf(filename, dirty.text, 2, false)
	republished := reported(showing(afterSave))
	if !slices.Equal(startLines(republished), []int{1}) {
		t.Fatalf("the saved report did not follow: %v", startLines(republished))
	}
	if _, found := hovers(afterSave, republished, 1, 1, root); !found {
		t.Error("no hover after saving")
	}
	if _, found := hovers(afterSave, republished, 0, 1, root); found {
		t.Error("a hover on the inserted header")
	}
	fresh := publish(t, root, showing(afterSave), reportAt("orders.ts", 2, 1, "array-repeated-membership"))
	if !slices.Equal(startLines(fresh), []int{1}) {
		t.Errorf("a new report: %v", startLines(fresh))
	}
}

func TestRetainedDiagnosticsWithholdAmbiguousDuplicateLines(t *testing.T) {
	const stable, repeated = "stable();", "repeated();"
	for _, test := range []struct{ before, after []string }{
		{[]string{repeated, stable}, []string{repeated, repeated, stable}},
		{[]string{repeated, repeated, stable}, []string{repeated, stable}},
	} {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{"orders.ts": strings.Join(test.before, "\n")})
		filename := filepath.Join(root, "orders.ts")
		report := []map[string]any{}
		for index, message := range test.before {
			made := reportAt("orders.ts", index+1, 1, "array-repeated-membership")
			made["message"] = message
			report = append(report, made)
		}
		initial := publish(t, root, showing(documentOf(filename, strings.Join(test.before, "\n"), 1, false)), report...)
		dirty := documentOf(filename, strings.Join(test.after, "\n"), 2, true)
		last := len(test.after) - 1
		if got := startLines(publish(t, root, showing(dirty), report...)); !slices.Equal(got, []int{last}) {
			t.Errorf("%v: %v", test.after, got)
		}
		if _, found := hovers(dirty, initial, 0, 1, root); found {
			t.Errorf("%v: a hover on an ambiguous line", test.after)
		}
		if _, found := hovers(dirty, initial, last, 1, root); !found {
			t.Errorf("%v: no hover on the unambiguous line", test.after)
		}
	}
}

func TestQuickFixesExcludeTheNextLineAtItsFirstColumn(t *testing.T) {
	root := t.TempDir()
	document := documentOf(filepath.Join(root, "orders.ts"), "first();\nsecond();", 1, false)
	workspace := openBuffer(root, document)
	entries := publish(t, root, showing(document), reportAt("orders.ts", 2, 1, "array-repeated-membership"))
	published := entries[0].diagnostic
	named := clientDiagnostic{Range: published.Range, Source: published.Source, Code: published.Code, Message: published.Message, Data: published.Data}
	for _, diagnostics := range [][]clientDiagnostic{nil, {named}} {
		for _, test := range []struct {
			startLine, endCharacter int
			offered                 bool
		}{{0, 0, false}, {0, 1, true}, {1, 0, true}} {
			params := &codeActionParams{Range: textRange{position{test.startLine, 0}, position{1, test.endCharacter}}}
			params.TextDocument.URI = entries[0].uri
			params.Context.Diagnostics = diagnostics
			if got := codeActions(entries, params, workspace, root); (len(got) > 0) != test.offered {
				t.Errorf("%d diagnostics, from line %d to column %d: %d actions", len(diagnostics), test.startLine, test.endCharacter, len(got))
			}
		}
	}
}

func TestAHoverFollowsTheFlaggedTokenAfterAnIndentationChange(t *testing.T) {
	root := t.TempDir()
	const before = "values.includes(item);"
	writeFiles(t, root, map[string]string{"orders.ts": before})
	filename := filepath.Join(root, "orders.ts")
	entries := publish(t, root, showing(documentOf(filename, before, 1, false)), reportAt("orders.ts", 1, 8, "array-repeated-membership"))
	dirty := documentOf(filename, "    "+before, 2, true)
	if at, found := hovers(dirty, entries, 0, 12, root); !found || at.Start.Character != 11 {
		t.Errorf("%v %v", at, found)
	}
	if _, found := hovers(dirty, entries, 0, 5, root); found {
		t.Error("a hover away from the token")
	}
}

func TestPathSpellingsAreOnlyOneFileWhereTheFileSystemSaysSo(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"node_modules/demo.ts": ""})
	alternate := filepath.Join(root, "NODE_MODULES")
	aliases := exists(alternate)
	if !aliases {
		writeFiles(t, root, map[string]string{"NODE_MODULES/demo.ts": ""})
	}
	want := func(name, filename, project string, deleted bool, kind changeKind) {
		t.Helper()
		if got := classifyChange(root, filename, project, deleted); got != kind {
			t.Errorf("%s: %v, want %v", name, got, kind)
		}
	}
	other := func(folding, distinct changeKind) changeKind {
		if aliases {
			return folding
		}
		return distinct
	}
	want("alternate dependency folder", filepath.Join(alternate, "demo.ts"), "", false, other(changeIgnored, changeSource))
	want("dependency folder", filepath.Join(root, "node_modules", "demo.ts"), "", false, changeIgnored)
	empty := t.TempDir()
	if got := classifyChange(empty, filepath.Join(empty, "TSCONFIG.JSON"), "", true); got != changeIgnored {
		t.Errorf("a deleted config with no evidence of folding: %v", got)
	}
	upper := filepath.Join(root, "TSCONFIG.JSON")
	writeFiles(t, root, map[string]string{"tsconfig.json": "{}"})
	if !aliases {
		want("an unlisted spelling beside the config", upper, "", true, changeIgnored)
	}
	if err := os.Remove(filepath.Join(root, "tsconfig.json")); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, root, map[string]string{"README": "x"})
	want("a deleted config in a folding folder", upper, "", true, other(changeConfig, changeIgnored))
	stored := filepath.Join(root, strings.ToUpper(dismissalsPath))
	want("a project config spelled like the dismissals", stored, strings.ToUpper(dismissalsPath), false, changeConfig)
}

func TestSeparatelyListedAliasLinksAreNotOneSpelling(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"README": "x", "tsconfig.json": "{}", "Src/orders.ts": "x"})
	// On a case-folding file system, or without the right to make file links, the alias cannot exist.
	if os.Symlink(filepath.Join(root, "README"), filepath.Join(root, "readme")) != nil {
		t.Skip("no separately listed alias")
	}
	if got := classifyChange(root, filepath.Join(root, "TSCONFIG.JSON"), "", true); got != changeIgnored {
		t.Errorf("an unrelated alias is evidence of folding: %v", got)
	}
	if err := os.Symlink(filepath.Join(root, "tsconfig.json"), filepath.Join(root, "TSCONFIG.JSON")); err != nil {
		t.Fatal(err)
	}
	if got := classifyChange(root, filepath.Join(root, "TSCONFIG.JSON"), "tsconfig.json", false); got != changeIgnored {
		t.Errorf("an alias is the configured file: %v", got)
	}
	if err := os.Mkdir(filepath.Join(root, "src"), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "Src", "orders.ts"), filepath.Join(root, "src", "orders.ts")); err != nil {
		t.Fatal(err)
	}
	if samePathSpelling(filepath.Join(root, "Src", "orders.ts"), filepath.Join(root, "src", "orders.ts")) {
		t.Error("separately listed parent folders are one spelling")
	}
}

func TestADirtyRelatedLocationWithoutASavedSnapshotKeepsTheFinding(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"orders.ts": "run();", "large.ts": "same();\n", "directory/keep": ""})
	large, directory := filepath.Join(root, "large.ts"), filepath.Join(root, "directory")
	if err := os.Truncate(large, 5*1024*1024); err != nil {
		t.Fatal(err)
	}
	report := reportAt("orders.ts", 1, 1, "duplicate-implementation")
	report["related"] = []any{map[string]any{"file": "large.ts", "line": float64(1), "column": float64(1)},
		map[string]any{"file": "directory", "line": float64(1), "column": float64(1)}}
	entries := publish(t, root, func(filename string) *editorDocument {
		if filename == large || filename == directory {
			return documentOf(filename, "same();\nchanged();", 1, true)
		}
		return diskDocument(filename)
	}, report)
	if len(entries) != 1 {
		t.Fatalf("%d findings", len(entries))
	}
	if related := entries[0].diagnostic.RelatedInformation; related == nil || len(*related) != 0 {
		t.Errorf("%+v", related)
	}
}

// decide writes a change to the store and shows it, as the server does.
func decide(t *testing.T, store *dismissals, transform func([]dismissalEntry) []dismissalEntry) {
	t.Helper()
	entries, err := store.write(transform)
	if err != nil {
		t.Fatal(err)
	}
	store.replace(entries)
}

func storedPath(root string) string { return filepath.Join(root, dismissalsPath) }

func TestDismissalCasingFollowsTheFileSystem(t *testing.T) {
	root := t.TempDir()
	original := dismissalEntry{file: filepath.Join(root, "Orders.ts"), ruleID: "rule"}
	alternate := dismissalEntry{file: filepath.Join(root, "orders.ts"), ruleID: "rule"}
	writeFiles(t, root, map[string]string{"Orders.ts": ""})
	aliases := exists(alternate.file)
	if !aliases {
		writeFiles(t, root, map[string]string{"orders.ts": "distinct"})
	}
	store := newDismissals(root, func(text string) { t.Error(text) })
	decide(t, store, addDismissal(original))
	if store.has(alternate) != aliases {
		t.Errorf("the other spelling: %v on a file system that folds case: %v", store.has(alternate), aliases)
	}
	decide(t, store, addDismissal(alternate))
	store.reload()
	want := 2
	if aliases {
		want = 1
	}
	if len(store.current) != want || store.current[0].file != original.file || !store.has(alternate) {
		t.Fatalf("%+v", store.current)
	}
	alternateStore := filepath.Join(root, strings.ToUpper(dismissalsPath))
	kind := changeIgnored
	if aliases {
		kind = changeDismissals
	}
	if got := classifyChange(root, alternateStore, "", false); got != kind {
		t.Errorf("the other spelling of the store: %v", got)
	}
	decide(t, store, removeDismissals([]dismissalEntry{alternate}))
	store.reload()
	if store.has(original) == aliases {
		t.Error("removing by the other spelling")
	}
	if aliases {
		if err := os.Remove(alternateStore); err != nil {
			t.Fatal(err)
		}
		if got := classifyChange(root, alternateStore, "", false); got != changeDismissals {
			t.Errorf("a deleted store: %v", got)
		}
	}
}

func TestAHandWrittenDismissalLeavesProtectedFindingsVisible(t *testing.T) {
	root := t.TempDir()
	protected := []string{"file-placement", "folder-boundary", "data-access-boundary", "query-mutates-state",
		"pg-transaction-on-pool", "prisma-scope-unverified", "drizzle-scope-unverified", "prisma-transaction-client-escape",
		"typeorm-transaction-client-escape", "orm-transaction-client-escape", "prisma-read-modify-write"}
	const allowed = "await-in-loop"
	stored := []string{}
	for _, rule := range append(slices.Clone(protected), allowed) {
		stored = append(stored, `{"file":"a.ts","ruleId":"`+rule+`"}`)
	}
	writeFiles(t, root, map[string]string{".loadwise/dismissed.json": "[" + strings.Join(stored, ",") + "]"})
	store := newDismissals(root, func(text string) { t.Error(text) })
	file := filepath.Join(root, "a.ts")
	for _, rule := range protected {
		if store.has(dismissalEntry{file: file, ruleID: rule}) {
			t.Errorf("%s is hidden", rule)
		}
	}
	if !store.has(dismissalEntry{file: file, ruleID: allowed}) {
		t.Errorf("%s is not hidden", allowed)
	}
}

func TestLegacyDismissalPathsStayInsideAndMarkersCannotBeEmpty(t *testing.T) {
	root := t.TempDir()
	var messages []string
	writeFiles(t, root, map[string]string{".loadwise/keep": ""})
	store := newDismissals(root, func(text string) { messages = append(messages, text) })
	load := func(members map[string]any) {
		encoded, err := jsonMarshal([]any{members})
		if err != nil {
			t.Fatal(err)
		}
		writeFiles(t, root, map[string]string{".loadwise/dismissed.json": string(encoded)})
		store.reload()
	}
	file := filepath.Join(root, "a.ts")
	empty, explicit := "", "1/1"
	entry := dismissalEntry{file: file, ruleID: "x", lineText: &empty, occurrence: &explicit}
	members := func(replaced map[string]any) map[string]any {
		made := map[string]any{"file": file, "ruleId": "x", "lineText": "", "occurrence": "1/1"}
		for name, value := range replaced {
			made[name] = value
		}
		return made
	}
	load(members(nil))
	if !store.has(entry) {
		t.Error("a legacy absolute path")
	}
	load(members(map[string]any{"lineText": "\nloadwise-occurrence:2/2#older"}))
	if len(store.current) != 1 || *store.current[0].occurrence != "1/1" || *store.current[0].lineText != "" {
		t.Errorf("an explicit occurrence overrides an embedded marker: %+v", store.current)
	}
	for _, invalid := range []map[string]any{
		members(map[string]any{"file": filepath.Join(root, "..", "a.ts")}),
		members(map[string]any{"occurrence": ""}),
		{"file": file, "ruleId": "x", "lineText": "a();\nloadwise-occurrence:"},
		members(map[string]any{"lineText": "a();\nloadwise-occurrence:"}),
	} {
		load(invalid)
		if len(store.current) != 0 {
			t.Errorf("%v is active", invalid)
		}
	}
	if len(messages) != 4 {
		t.Errorf("%q", messages)
	}
}

func TestABrokenDismissalFileHidesNothing(t *testing.T) {
	line := "a();"
	for _, test := range []struct {
		name     string
		damage   func(t *testing.T, stored string)
		reported string
	}{
		{"broken JSON", func(t *testing.T, stored string) {
			writeFiles(t, filepath.Dir(stored), map[string]string{"dismissed.json": "{"})
		}, "cannot be read"},
		{"a directory in its place", func(t *testing.T, stored string) {
			if err := os.Remove(stored); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(stored, 0o777); err != nil {
				t.Fatal(err)
			}
		}, "must be a regular file"},
	} {
		root := t.TempDir()
		var messages []string
		store := newDismissals(root, func(text string) { messages = append(messages, text) })
		entry := dismissalEntry{file: filepath.Join(root, "a.ts"), ruleID: "x", lineText: &line}
		decide(t, store, addDismissal(entry))
		test.damage(t, storedPath(root))
		store.reload()
		if store.has(entry) || !strings.Contains(strings.Join(messages, "\n"), test.reported) {
			t.Errorf("%s: active %v, %q", test.name, store.has(entry), messages)
		}
		if _, err := store.write(removeDismissals([]dismissalEntry{entry})); err == nil || !strings.Contains(err.Error(), "left unchanged") {
			t.Errorf("%s: %v", test.name, err)
		}
	}
}

func TestAFailedDismissalWriteChangesNothing(t *testing.T) {
	root := t.TempDir()
	// A file where the .loadwise folder should be makes the write fail.
	writeFiles(t, root, map[string]string{".loadwise": ""})
	store := newDismissals(root, func(string) {})
	entry := dismissalEntry{file: filepath.Join(root, "a.ts"), ruleID: "x"}
	if _, err := store.write(addDismissal(entry)); err == nil {
		t.Fatal("the write succeeded")
	}
	if store.has(entry) || len(store.current) != 0 {
		t.Errorf("%+v", store.current)
	}
}

func TestADirtyDeletedTargetMakesItsFixStale(t *testing.T) {
	root := t.TempDir()
	filename := filepath.Join(root, "gone.ts")
	workspace := openBuffer(root, documentOf(filename, "one();", 1, true))
	refusedAsStale(t, singleFix(filename, 1, "one();", "two();"), workspace, "a deleted file")
}

func TestAMultilineFixRefusesADuplicatedLastLine(t *testing.T) {
	root := t.TempDir()
	const before = "if (ready)\n  await save();"
	writeFiles(t, root, map[string]string{"orders.ts": before + "\ncommit();"})
	filename := filepath.Join(root, "orders.ts")
	duplicate := documentOf(filename, before+"\n  await save();\ncommit();", 2, true)
	refusedAsStale(t, singleFix(filename, 1, before, "if (ready) await saveAll();"), openBuffer(root, duplicate), "duplicate")
}

func TestFixAllUsesOneDocumentVersionPerRequest(t *testing.T) {
	root := t.TempDir()
	const saved = "one();\r\ntwo();\r\nthree();"
	writeFiles(t, root, map[string]string{"orders.ts": saved})
	filename := filepath.Join(root, "orders.ts")
	fixes := []*workspaceFix{}
	for index, before := range []string{"one();", "two();", "three();"} {
		fixes = append(fixes, singleFix(filename, index+1, before, strings.ToUpper(before)))
	}
	reads, document := 0, documentOf(filename, "// header\r\n"+saved, 2, true)
	workspace := diskWorkspace(root)
	workspace.documentFor = func(string, string) *editorDocument {
		reads++
		return document
	}
	planned, applied, _, _ := fixAllEdit(fixes, workspace)
	changes := changesOf(planned)
	if applied != 3 || reads != 1 || len(changes) != 1 || *changes[0].TextDocument.Version != 2 {
		t.Fatalf("applied %d, %d reads, %s", applied, reads, encodedEdit(t, planned))
	}
	lines := []int{}
	for _, made := range changes[0].Edits {
		lines = append(lines, made.Range.Start.Line)
	}
	if !slices.Equal(lines, []int{1, 2, 3}) {
		t.Errorf("lines %v", lines)
	}
	document = documentOf(filename, strings.Replace(saved, "one();", "different();", 1), 3, true)
	if _, applied, skipped, _ := fixAllEdit(fixes, workspace); applied != 2 || skipped != 1 || reads != 2 {
		t.Errorf("after typing: applied %d, skipped %d, %d reads", applied, skipped, reads)
	}
}

func TestDirtyFixesLensesAndDiagnosticsFollowTheSameLine(t *testing.T) {
	const target = "save();"
	for index, test := range []struct {
		saved        []string
		line         int
		live         []string
		expectedLine int
	}{
		{[]string{"start();", target, "end();"}, 2, []string{"changed();", target, target, "end();"}, 0},
		{[]string{target, target, "end();"}, 1, []string{target, "changed();"}, 0},
		{[]string{"start();", target, "end();"}, 2, []string{"log();", "log();", target, "end();"}, 3},
		{[]string{target, "start();", target}, 3, []string{target, "changed();", target}, 3},
	} {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{"orders.ts": strings.Join(test.saved, "\n")})
		filename := filepath.Join(root, "orders.ts")
		report := fixFinding("orders.ts", test.line, target, "batch();", false)
		dirty := documentOf(filename, strings.Join(test.live, "\n"), 2, true)
		initial := publish(t, root, showing(documentOf(filename, strings.Join(test.saved, "\n"), 1, false)), report)
		retained := publish(t, root, showing(dirty), report)
		lenses := codeLenses(initial, fileURI(filename), dirty, root)
		if test.expectedLine == 0 {
			if len(retained) != 0 || len(lenses) != 0 {
				t.Errorf("%d: %d diagnostics, %d lenses", index, len(retained), len(lenses))
			}
			continue
		}
		if len(retained) != 1 || len(lenses) == 0 || retained[0].diagnostic.Range.Start.Line != test.expectedLine-1 ||
			lenses[0].Range.Start.Line != test.expectedLine-1 {
			t.Errorf("%d: %v, %+v", index, startLines(retained), lenses)
		}
		workspace := openBuffer(root, dirty)
		fix := initial[0].anchor.fix
		individual, problem := fixEditOf(fix, workspace, -1)
		bulk, applied, _, _ := fixAllEdit([]*workspaceFix{fix}, workspace)
		if individual == nil || applied != 1 || encodedEdit(t, bulk) != encodedEdit(t, individual) {
			t.Errorf("%d: fix all differs from the direct fix: %q", index, problem)
		}
		params := &codeActionParams{Range: textRange{position{test.expectedLine - 1, 0}, position{test.expectedLine - 1, 1}}}
		offered := codeActions(initial, params, workspace, root)
		if !slices.ContainsFunc(offered, func(action codeAction) bool {
			return action.Edit != nil && individual != nil && encodedEdit(t, &fixEdit{edit: *action.Edit}) == encodedEdit(t, individual)
		}) {
			t.Errorf("%d: the quick fix on the moved line: %+v", index, offered)
		}
	}
}

func TestFirstLineFixesFollowTheClientViewOfAByteOrderMark(t *testing.T) {
	root := t.TempDir()
	const before, after = "load();", "batch();"
	writeFiles(t, root, map[string]string{"orders.ts": byteOrderMark + before + "\r\nnext();"})
	filename := filepath.Join(root, "orders.ts")
	if got := diskDocument(filename).line(0); got != before {
		t.Fatalf("the saved text keeps the mark: %q", got)
	}
	for _, reportedMark := range []string{"", byteOrderMark} {
		fix := singleFix(filename, 1, reportedMark+before, reportedMark+after)
		dirtyFix := func(text string) (*fixEdit, string) {
			return fixEditOf(fix, openBuffer(root, documentOf(filename, text, 2, true)), -1)
		}
		for _, visibleMark := range []string{"", byteOrderMark} {
			planned, problem := dirtyFix(visibleMark + before + "\r\nchanged();")
			changes := changesOf(planned)
			offset := jskit.Length(visibleMark)
			want := textEdit{textRange{position{0, offset}, position{0, offset + len(before)}}, after}
			if len(changes) != 1 || !slices.Equal(changes[0].Edits, []textEdit{want}) {
				t.Errorf("mark reported %d, visible %d: %q %+v", len(reportedMark), offset, problem, changes)
			}
		}
		shifted, problem := dirtyFix("// header\r\n" + before + "\r\nnext();")
		if changes := changesOf(shifted); len(changes) != 1 || changes[0].Edits[0].Range.Start.Line != 1 {
			t.Errorf("shifted: %q", problem)
		}
		if _, problem := dirtyFix("edited();\r\nnext();"); !strings.Contains(problem, "changed since the last scan") {
			t.Errorf("edited: %q", problem)
		}
	}
}

func TestFixAllCombinesOnlyCompatibleImportAdditions(t *testing.T) {
	root := t.TempDir()
	const sourceImport = "import { x } from './pkg';"
	names := func(bindings string) string { return "import { " + bindings + " } from './pkg';" }
	writeFiles(t, root, map[string]string{"orders.ts": sourceImport + "\none();\ntwo();"})
	filename := filepath.Join(root, "orders.ts")
	fix := func(afterImport string, line int, before, after string) *workspaceFix {
		made := singleFix(filename, 1, sourceImport, afterImport)
		made.Changes = append(made.Changes, singleFix(filename, line, before, after).Changes...)
		return made
	}
	first, second := fix(names("x, a"), 2, "one();", "a();"), fix(names("x, b"), 3, "two();", "b();")
	combined, applied, _, _ := fixAllEdit([]*workspaceFix{first, second}, diskWorkspace(root))
	changes := changesOf(combined)
	texts := []string{}
	if len(changes) == 1 {
		for _, made := range changes[0].Edits {
			texts = append(texts, made.NewText)
		}
	}
	if applied != 2 || !slices.Equal(texts, []string{names("x, a, b"), "a();", "b();"}) {
		t.Fatalf("applied %d: %q", applied, texts)
	}
	alone, _ := fixEditOf(first, diskWorkspace(root), -1)
	for index, conflict := range []*workspaceFix{
		fix(names("x, b as a"), 3, "two();", "other();"),
		fix(names("b"), 3, "two();", "other();"),
		fix("import { x, b } from './other';", 3, "two();", "other();"),
		fix(names("x, b"), 2, "one();", "other();"),
	} {
		result, applied, skipped, _ := fixAllEdit([]*workspaceFix{first, conflict}, diskWorkspace(root))
		if applied != 1 || skipped != 1 || encodedEdit(t, result) != encodedEdit(t, alone) {
			t.Errorf("%d: applied %d, skipped %d, %s", index, applied, skipped, encodedEdit(t, result))
		}
	}
	writeFiles(t, root, map[string]string{"orders.ts": names("renamed") + "\none();\ntwo();"})
	if _, applied, _, _ := fixAllEdit([]*workspaceFix{first, second}, diskWorkspace(root)); applied != 0 {
		t.Errorf("a changed import: applied %d", applied)
	}
}

func TestNewFilesComeFirstAndTheirMissingFoldersAreListed(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, root, map[string]string{"orders.ts": "one();\n"})
	filename, created := filepath.Join(root, "orders.ts"), filepath.Join(root, "migrations", "v1", "001.sql")
	fix := singleFix(filename, 1, "one();", "ONE();")
	fix.Changes = append(fix.Changes, change{File: "migrations/v1/001.sql", Filename: created, Line: 1, After: "CREATE INDEX;\n", Create: true})
	planned, problem := fixEditOf(fix, diskWorkspace(root), -1)
	if planned == nil || !slices.Equal(planned.createdFiles, []string{created}) {
		t.Fatalf("%q", problem)
	}
	kinds := []string{}
	for _, made := range changesOf(planned) {
		kind := made.Kind
		if kind == "" {
			kind = "edit"
		}
		kinds = append(kinds, kind)
	}
	if !slices.Equal(kinds, []string{"create", "edit", "edit"}) {
		t.Errorf("%v", kinds)
	}
	want := []string{filepath.Join(root, "migrations"), filepath.Join(root, "migrations", "v1")}
	if got := missingFolders([]string{created}); !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
}

func TestWorkspaceEditsPreserveInvalidDiskBytes(t *testing.T) {
	root := t.TempDir()
	const invalidText = "//\xe9\n"
	writeFiles(t, root, map[string]string{"safe.ts": "one();\n", "legacy.ts": invalidText})
	legacy := filepath.Join(root, "legacy.ts")
	invalid := singleFix(legacy, 1, "one();", "two();")
	create := singleFix(legacy, 1, "one();", "two();")
	create.Changes[0].Create = true
	for name, fix := range map[string]*workspaceFix{"edit": invalid, "create": create} {
		planned, problem := fixEditOf(fix, diskWorkspace(root), -1)
		if planned != nil || !strings.Contains(problem, "Invalid UTF-8") || !strings.Contains(problem, "legacy.ts") {
			t.Errorf("%s: %q", name, problem)
		}
	}
	safe := singleFix(filepath.Join(root, "safe.ts"), 1, "one();", "two();")
	if _, applied, _, problem := fixAllEdit([]*workspaceFix{safe, invalid}, diskWorkspace(root)); applied != 0 || !strings.Contains(problem, "Invalid UTF-8") {
		t.Errorf("fix all: applied %d, %q", applied, problem)
	}
	if kept, err := os.ReadFile(legacy); err != nil || string(kept) != invalidText {
		t.Errorf("%q %v", kept, err)
	}
}

func TestASavedLineShiftCannotRedirectAFixToAnIdenticalCall(t *testing.T) {
	root := t.TempDir()
	const before = "one();"
	const saved = before + "\ntwo();\n" + before
	const shifted = "// header\n// details\n" + saved
	writeFiles(t, root, map[string]string{"orders.ts": saved})
	filename := filepath.Join(root, "orders.ts")
	report := fixFinding("orders.ts", 3, before, "batch();", false)
	closedReport := reportOf(t, root, notDismissed, fixFinding("orders.ts", 3, before, "batch();", false))
	closed := closedReport(diskDocument)
	published := reportOf(t, root, notDismissed, report)
	document := documentOf(filename, saved, 1, false)
	workspace := diskWorkspace(root)
	workspace.documentFor = func(string, string) *editorDocument { return document }
	current := func(string) *editorDocument { return document }
	entries := published(current)
	at := position{2, 1}
	if inlineFixAt(document, entries, at) == nil {
		t.Fatal("no inline fix before the shift")
	}
	writeFiles(t, root, map[string]string{"orders.ts": shifted})
	document = documentOf(filename, shifted, 2, false)
	for name, stale := range map[string][]*publishedFinding{"published": entries, "republished": published(current),
		"closed": closed, "reopened": closedReport(current)} {
		refusedAsStale(t, stale[0].anchor.fix, workspace, name)
		if lenses := codeLenses(stale, stale[0].uri, document, root); len(lenses) != 0 {
			t.Errorf("%s: %d lenses", name, len(lenses))
		}
		if inlineFixAt(document, stale, at) != nil {
			t.Errorf("%s: an inline fix", name)
		}
	}
	document = documentOf(filename, shifted+"\n// typing", 3, true)
	if _, applied, _, _ := fixAllEdit([]*workspaceFix{entries[0].anchor.fix}, workspace); applied != 0 {
		t.Error("typing brought the stale fix back")
	}
	fresh := publish(t, root, current, fixFinding("orders.ts", 5, before, "batch();", false))
	if planned, problem := fixEditOf(fresh[0].anchor.fix, workspace, -1); planned == nil {
		t.Errorf("the new report: %q", problem)
	}
}

func TestAMultiFileFixChecksEveryTargetBeforeApplyingAnything(t *testing.T) {
	root := t.TempDir()
	const saved = "function orders() {\n  load();\n  save();\n}"
	writeFiles(t, root, map[string]string{"orders.ts": saved, "helpers.ts": saved})
	secondary := filepath.Join(root, "helpers.ts")
	changes := []any{}
	for _, made := range []struct {
		file   string
		line   int
		before string
	}{{"orders.ts", 2, "  load();"}, {"helpers.ts", 2, "  load();"}, {"helpers.ts", 3, "  save();"}} {
		changes = append(changes, map[string]any{"file": made.file, "line": float64(made.line), "before": made.before, "after": strings.ToUpper(made.before)})
	}
	report := reportAt("orders.ts", 2, 3, "batch")
	report["fix"] = map[string]any{"changes": changes}
	reads := map[string]int{}
	workspace := diskWorkspace(root)
	workspace.documentFor = func(filename, diskFile string) *editorDocument {
		reads[filepath.Base(filename)]++
		return diskDocument(diskFile)
	}
	entries := publish(t, root, func(filename string) *editorDocument { return workspace.documentFor(filename, filename) }, report)
	fix := entries[0].anchor.fix
	for round := 1; round <= 2; round++ {
		if reads["orders.ts"] != round || reads["helpers.ts"] != round {
			t.Fatalf("round %d reads %v", round, reads)
		}
		if round == 1 {
			if _, applied, _, problem := fixAllEdit([]*workspaceFix{fix}, workspace); applied != 1 {
				t.Fatalf("applied %d %q", applied, problem)
			}
		}
	}
	writeFiles(t, root, map[string]string{"helpers.ts": strings.Replace(saved, "orders", "invoices", 1)})
	refusedAsStale(t, fix, workspace, "another target changed")
	if stale, _, _, _ := fixAllEdit([]*workspaceFix{fix}, workspace); len(changesOf(stale)) != 0 {
		t.Errorf("%s", encodedEdit(t, stale))
	}

	writeFiles(t, root, map[string]string{"helpers.ts": saved})
	dirty := documentOf(secondary, "// note\n"+saved, 2, true)
	workspace.documentFor = func(filename, diskFile string) *editorDocument {
		if filename == secondary {
			return dirty
		}
		return diskDocument(diskFile)
	}
	planned, problem := fixEditOf(fix, workspace, -1)
	made := changesOf(planned)
	if len(made) != 2 || len(made[1].Edits) != 2 || made[1].Edits[0].Range.Start.Line != 2 || made[1].Edits[1].Range.Start.Line != 3 {
		t.Errorf("%q %+v", problem, made)
	}
}

func dismissedScan(t *testing.T, root, file, ruleID string, store *dismissals, lines ...int) []*publishedFinding {
	t.Helper()
	findings := []map[string]any{}
	for _, line := range lines {
		findings = append(findings, reportAt(file, line, 3, ruleID))
	}
	return publishWith(t, root, diskDocument, store.has, findings...)
}

func TestDismissalsDistinguishRepeatedStatementsAfterReopeningAndShifts(t *testing.T) {
	root := t.TempDir()
	const file, rule = "images.tsx", "image-missing-alt"
	const common, distinct = `return <img src="icon" />;`, `return <img src="avatar" />;`
	source := ""
	for index, line := range []string{common, common, distinct} {
		source += "function Icon" + jsonNumber(index) + "() {\n  " + line + "\n}\n"
	}
	shift := 0
	open := func() *dismissals { return newDismissals(root, func(text string) { t.Error(text) }) }
	scan := func() []*publishedFinding {
		return dismissedScan(t, root, file, rule, open(), 8+shift, 5+shift, 2+shift)
	}
	want := func(name string, lines ...int) {
		t.Helper()
		if got := reportedLines(scan()); !slices.Equal(got, lines) {
			t.Errorf("%s: %v, want %v", name, got, lines)
		}
	}
	writeFiles(t, root, map[string]string{file: source})
	found := scan()
	index := slices.IndexFunc(found, func(entry *publishedFinding) bool { return entry.anchor.line == 2 })
	if index < 0 {
		t.Fatalf("%v", reportedLines(found))
	}
	decide(t, open(), addDismissal(found[index].anchor.dismissal))
	want("dismissed", 8, 5)
	shift = 1
	writeFiles(t, root, map[string]string{file: "// Header\n" + source})
	want("shifted", 9, 6)

	// Clients that predate occurrences read and write only three fields and match lineText literally.
	read := readDismissalFile(storedPath(root), root)
	saved, err := serializeDismissals(root, read.entries)
	if err != nil || strings.Contains(saved, `"occurrence"`) || !strings.Contains(saved, "loadwise-occurrence:") {
		t.Errorf("%q %v", saved, err)
	}
	write := func(lineTexts ...string) {
		rows := []any{}
		for _, text := range lineTexts {
			rows = append(rows, map[string]any{"file": file, "ruleId": rule, "lineText": text})
		}
		encoded, err := jsonMarshal(rows)
		if err != nil {
			t.Fatal(err)
		}
		writeFiles(t, root, map[string]string{".loadwise/dismissed.json": string(encoded)})
	}
	write(common, distinct)
	want("older entries, ambiguous for the repeated statement", 6, 3)
	decide(t, open(), addDismissal(dismissalEntry{file: filepath.Join(root, file), ruleID: rule}))
	want("the whole file")
}

func TestAReplacementDuplicateCannotInheritAStaleDismissal(t *testing.T) {
	const file, rule = "images.tsx", "a11y-img-missing-alt"
	for _, sharedContext := range []bool{false, true} {
		root := t.TempDir()
		store := newDismissals(root, func(text string) { t.Error(text) })
		scan := func(header string, names ...string) []*publishedFinding {
			lines, findings := []string{}, []int{}
			for _, name := range names {
				lines = append(lines, "function "+name+"() {")
				if sharedContext {
					lines = append(lines, "  // same adjacent code")
				}
				lines = append(lines, `  return <img src="icon" />;`)
				findings = append(findings, strings.Count(header, "\n")+len(lines))
				lines = append(lines, "}")
			}
			writeFiles(t, root, map[string]string{file: header + strings.Join(lines, "\n")})
			return dismissedScan(t, root, file, rule, store, findings...)
		}
		found := scan("", "A", "B")
		decide(t, store, addDismissal(found[0].anchor.dismissal))
		for _, test := range []struct {
			name, header string
			functions    []string
			shown        int
		}{
			{"the same code", "", []string{"A", "B"}, 1},
			{"an unrelated header", "// unrelated header\n", []string{"A", "B"}, 1},
			{"only the other", "", []string{"B"}, 1},
			{"a replacement", "", []string{"B", "C"}, 2},
			{"a reordered replacement", "", []string{"C", "B"}, 2},
		} {
			if got := scan(test.header, test.functions...); len(got) != test.shown {
				t.Errorf("shared context %v, %s: %v", sharedContext, test.name, reportedLines(got))
			}
		}
	}
}

func TestARepeatedFindingKeepsItsDismissalIdentityWhileDirty(t *testing.T) {
	root := t.TempDir()
	loop := func(name string) string {
		return "async function " + name + "(items) {\n  for (const item of items) {\n    await save(item);\n  }\n}\n"
	}
	saved := loop("first") + loop("second")
	writeFiles(t, root, map[string]string{"save.ts": saved})
	filename := filepath.Join(root, "save.ts")
	store := newDismissals(root, func(text string) { t.Error(text) })
	scan := func(dirty bool) []*publishedFinding {
		text, version := saved, 1
		if dirty {
			text, version = saved+"// note\n", 2
		}
		return publishWith(t, root, showing(documentOf(filename, text, version, dirty)), store.has,
			reportAt("save.ts", 3, 5, "await-in-loop"), reportAt("save.ts", 8, 5, "await-in-loop"))
	}
	clean, edited := scan(false), scan(true)
	for index, entry := range clean {
		if got, want := orAbsent(edited[index].anchor.dismissal.occurrence), orAbsent(entry.anchor.dismissal.occurrence); got != want {
			t.Errorf("finding %d: %q while dirty, %q saved", index, got, want)
		}
	}
	decide(t, store, addDismissal(clean[0].anchor.dismissal))
	if got := reportedLines(scan(true)); !slices.Equal(got, []int{8}) {
		t.Errorf("dismissed saved, shown dirty: %v", got)
	}
	decide(t, store, removeDismissals(store.current))
	decide(t, store, addDismissal(scan(true)[0].anchor.dismissal))
	if got := reportedLines(scan(false)); !slices.Equal(got, []int{8}) {
		t.Errorf("dismissed dirty, shown saved: %v", got)
	}
}

func TestPythonDismissalsDistinguishReplacementFunctions(t *testing.T) {
	root := t.TempDir()
	store := newDismissals(root, func(text string) { t.Error(text) })
	scan := func(header, firstName string) []*publishedFinding {
		source := header
		for _, name := range []string{firstName, "second"} {
			source += "def " + name + "(items):\n    # shared context\n    result = items.count(1)\n    return result\n"
		}
		writeFiles(t, root, map[string]string{"labels.py": source})
		offset := strings.Count(header, "\n")
		return dismissedScan(t, root, "labels.py", "repeated-count", store, 3+offset, 7+offset)
	}
	decide(t, store, addDismissal(scan("", "first")[0].anchor.dismissal))
	if got := reportedLines(scan("def unrelated():\n    pass\n\n", "first")); !slices.Equal(got, []int{10}) {
		t.Errorf("after a shift: %v", got)
	}
	if got := reportedLines(scan("", "replacement")); !slices.Equal(got, []int{3, 7}) {
		t.Errorf("after a replacement: %v", got)
	}
}

func TestWatchedAndClassifiedInputsAgree(t *testing.T) {
	root := t.TempDir()
	watched := func(globs []string, file string) bool {
		return slices.ContainsFunc(globs, func(glob string) bool { return globPattern(glob).MatchString(file) })
	}
	for kind, files := range map[changeKind]string{
		changeSource: "App.svelte src/App.vue index.html views/page.astro view.html.jinja view.htm.j2 view.html.jinja2 pod.yml " +
			"deploy/service.yaml orders.php orders.rb deploy/Dockerfile deploy/api.Dockerfile deploy/.env deploy/.env.production " +
			"deploy/docker-compose.yml deploy/compose.yaml",
		changeConfig: "loadwise.config.json loadwise.config.jsonc packages/api/loadwise.config.jsonc api.Loadwise-Rules.JSON",
	} {
		for _, file := range strings.Fields(files) {
			if !watched(watchedGlobs(), file) {
				t.Errorf("%s is not watched", file)
			}
			for _, deleted := range []bool{false, true} {
				if got := classifyChange(root, filepath.Join(root, filepath.FromSlash(file)), "", deleted); got != kind {
					t.Errorf("%s (deleted %v): %v, want %v", file, deleted, got, kind)
				}
			}
		}
	}
	for _, file := range []string{"data.jinja", "config/editor.json"} {
		if got := classifyChange(root, filepath.Join(root, filepath.FromSlash(file)), "", false); got != changeIgnored {
			t.Errorf("%s: %v", file, got)
		}
	}
	if got := classifyChange(root, filepath.Join(root, "config", "editor.json"), "config/editor.json", false); got != changeConfig {
		t.Errorf("a project setting with any name: %v", got)
	}
}

func TestEglotGetsTheFullWatcherList(t *testing.T) {
	if !slices.Equal(watchPatternsFor("Visual Studio Code"), watchedGlobs()) {
		t.Error("another client gets different globs")
	}
	globs := watchPatternsFor("Eglot")
	alternatives := regexp.MustCompile(`\{([^{}]+)\}`)
	singleStar := regexp.MustCompile(`(^|[^*])\*([^*]|$)`)
	patterns := []string{}
	for _, glob := range globs {
		for _, match := range alternatives.FindAllStringSubmatch(glob, -1) {
			if strings.ContainsAny(match[1], "[*") {
				t.Errorf("Eglot cannot read %s", glob)
			}
		}
		// Eglot treats a single star as one or more characters.
		patterns = append(patterns, singleStar.ReplaceAllString(glob, "${1}?*${2}"))
	}
	for _, name := range strings.Fields("orders.ts orders.TS view.HTML.Jinja2 service.YAML .Loadwise-Rules.json Jenkinsfile " +
		"JENKINSFILE.build ci.Jenkinsfile .htaccess Nginx.conf httpd.dev.conf.template conf.d/nested/app.CONF " +
		"sites-enabled/web.conf.template tsconfig.json jsconfig.json .env .ENV Dockerfile DOCKERFILE api.Dockerfile " +
		"api.DOCKERFILE Dockerfile.prod DockeRfile.prod") {
		for _, file := range []string{name, "packages/app/" + name} {
			if !slices.ContainsFunc(patterns, func(glob string) bool { return globPattern(glob).MatchString(file) }) {
				t.Errorf("Eglot misses %s", file)
			}
		}
	}
}
