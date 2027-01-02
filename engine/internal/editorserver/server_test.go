package editorserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseArguments(t *testing.T) {
	for _, test := range []struct {
		args   []string
		parent string
		ok     bool
	}{
		{nil, "", true},
		{[]string{"--stdio"}, "", true},
		{[]string{"--stdio", "--clientProcessId=12"}, "12", true},
		{[]string{"--clientProcessId", "7"}, "7", true},
		{[]string{"--clientProcessId", "seven"}, "", false},
		{[]string{"--socket=1"}, "", false},
	} {
		parent, err := ParseArguments(test.args)
		if parent != test.parent || (err == nil) != test.ok {
			t.Errorf("%v: %q %v", test.args, parent, err)
		}
	}
}

func TestContentChangesCountUTF16Units(t *testing.T) {
	text := "a😀b\r\nsecond\rthird\n"
	for _, test := range []struct {
		from, to position
		insert   string
		want     string
	}{
		{position{0, 3}, position{0, 4}, "c", "a😀c\r\nsecond\rthird\n"},
		{position{1, 0}, position{1, 6}, "2", "a😀b\r\n2\rthird\n"},
		{position{2, 99}, position{2, 99}, "!", "a😀b\r\nsecond\rthird!\n"},
		{position{9, 0}, position{9, 0}, "end", text + "end"},
		{position{0, 4}, position{1, 0}, " ", "a😀b second\rthird\n"},
	} {
		made := contentChange{Range: &textRange{test.from, test.to}, Text: test.insert}
		if got := applyContentChange(text, made); got != test.want {
			t.Errorf("%v-%v: %q, want %q", test.from, test.to, got, test.want)
		}
	}
	if got := applyContentChange(text, contentChange{Text: "whole"}); got != "whole" {
		t.Errorf("full change: %q", got)
	}
}

func TestIncrementalChangesIgnoreReplayedAndOlderVersions(t *testing.T) {
	server, _ := noticeServer()
	server.notification("textDocument/didOpen", []byte(`{"textDocument":{"uri":"untitled:orders","version":1,"text":"😀b"}}`))
	insert := []byte(`{"textDocument":{"uri":"untitled:orders","version":3},"contentChanges":[
		{"range":{"start":{"line":0,"character":2},"end":{"line":0,"character":2}},"text":"a"}]}`)
	server.notification("textDocument/didChange", insert)
	server.notification("textDocument/didChange", insert)
	document := server.documents["untitled:orders"]
	if document.text != "😀ab" {
		t.Errorf("duplicate insertion: %q", document.text)
	}
	server.notification("textDocument/didChange", []byte(`{"textDocument":{"uri":"untitled:orders","version":2},"contentChanges":[{"text":"old"}]}`))
	if document.text != "😀ab" || document.version != 3 {
		t.Errorf("stale change replaced the latest buffer: %q v%d", document.text, document.version)
	}
}

func TestInlineFixPreservesDocumentLineEndings(t *testing.T) {
	for _, eol := range []string{"\r", "\r\n", "\n"} {
		document := newDocument("orders.ts", "one();"+eol+"two();", "", nil, false)
		fix := &workspaceFix{Changes: []change{{Filename: document.filename, Line: 2, Before: "two();", After: "a();\nb();"}}}
		inline := exactInlineFix(fix, document, position{1, 0}, document.line(1))
		if inline == nil || inline.InsertText != "a();"+eol+"b();" {
			t.Errorf("line ending %q: %+v", eol, inline)
		}
	}
}

func TestSettings(t *testing.T) {
	defaults := mergedSettings()
	if !defaults.enabled || !defaults.codeLens || !defaults.inlineRecommendations || defaults.tabAutofix || defaults.severity != "default" {
		t.Errorf("defaults: %+v", defaults)
	}
	first := settingsFrom(map[string]any{"loadwise": map[string]any{"severity": "error", "codeLens": false, "cli": "/a", "cliFromProject": true}})
	second := settingsFrom(map[string]any{"severity": "loud", "enabled": "yes", "project": "tsconfig.json"})
	merged := mergedSettings(first, second)
	if merged.severity != "error" || merged.codeLens || !merged.enabled || merged.project != "tsconfig.json" || !merged.cliFromProject {
		t.Errorf("merged: %+v", merged)
	}
	if merged.scanKey() == defaults.scanKey() {
		t.Error("a CLI or project setting changes what is scanned")
	}
	if len(settingsFrom("text")) != 0 {
		t.Error("a setting of any other shape is ignored")
	}
}

func TestExplicitProject(t *testing.T) {
	root := t.TempDir()
	for setting, want := range map[string]string{
		"": "", "  ": "", "--fix": "", ".": "", "..": "", "../x.json": "", filepath.Dir(root): "",
		" app/tsconfig.json ": filepath.Join("app", "tsconfig.json"), filepath.Join(root, "t.json"): "t.json",
	} {
		if got := explicitProject(root, setting); got != want {
			t.Errorf("%q: %q, want %q", setting, got, want)
		}
	}
}

func TestScanKeyTracksProjectCLIFallback(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.js")
	explicit := settings{cli: missing}
	discovered := settings{cli: missing, cliFromProject: true}
	session := scanSession{sessionOptions: sessionOptions{defaultCli: "bundled.js", log: func(string) {}}}
	if session.chosenScript(explicit) != missing || session.chosenScript(discovered) != session.defaultCli {
		t.Fatal("only a discovered CLI may fall back to the bundled checkers")
	}
	if explicit.scanKey() == discovered.scanKey() {
		t.Error("changing the fallback policy must invalidate the previous scan")
	}
}

func TestConfigProblem(t *testing.T) {
	root := t.TempDir()
	name := loadwiseConfigNames[0]
	if err := os.WriteFile(filepath.Join(root, name), []byte("{"), 0o666); err != nil {
		t.Fatal(err)
	}
	problem := configProblemOf(root, "Invalid JSON in "+name+":2:3: unexpected end\n")
	if problem == nil || problem.line != 2 || problem.column != 3 || problem.message != name+":2:3: unexpected end" {
		t.Fatalf("%+v", problem)
	}
	if problem := configProblemOf(root, "Invalid "+name+":"); problem == nil || problem.message != name+": Invalid configuration" {
		t.Errorf("no detail: %+v", problem)
	}
	for _, reason := range []string{"Invalid ../outside.json: no", "Invalid package.json: no", "something else"} {
		if configProblemOf(root, reason) != nil {
			t.Errorf("%q names no config of this folder", reason)
		}
	}
}

func TestFirstLine(t *testing.T) {
	long := strings.Repeat("x", 200)
	for note, want := range map[string]string{
		"":                           "The checker reported incomplete coverage.",
		"  \nFailed to read a.ts\nb": "Failed to read a.ts.",
		"2 findings hidden by earlier review verdicts (loadwise agent verdicts list)\nBoom!": "Boom!",
		"Note: no frontend sources\nNote: skipped one":                                       "Note: skipped one.",
		long: strings.Repeat("x", 159) + "…",
		"Note: no tsconfig.json or jsconfig.json in " + long + "; skipped 3 files": "No tsconfig.json or jsconfig.json found; skipped 3 files",
	} {
		if got := firstLine(note); got != want {
			t.Errorf("%q: %q, want %q", note, got, want)
		}
	}
}

func TestMayBePartlyApplied(t *testing.T) {
	two := []*documentChange{{}, {Kind: "create"}}
	edit := workspaceEditValue{DocumentChanges: &two}
	zero, one := 0, 1
	for _, test := range []struct {
		handling string
		failed   *int
		want     bool
	}{
		{"", nil, true}, {"abort", &one, true}, {"abort", &zero, false}, {"transactional", &one, false}, {"textOnlyTransactional", &one, true},
	} {
		if got := mayBePartlyApplied(test.handling, edit, test.failed); got != test.want {
			t.Errorf("%s: %v", test.handling, got)
		}
	}
}

func TestDescribeDismissal(t *testing.T) {
	root := t.TempDir()
	folder := &folderState{root: root}
	file := filepath.Join(root, "src", "a.ts")
	empty, second := "", "2/3#abc"
	for _, test := range []struct {
		entry dismissalEntry
		want  string
	}{
		{dismissalEntry{file: file, ruleID: "r"}, "1. r — src/a.ts — Whole file"},
		{dismissalEntry{file: file, ruleID: "r", lineText: &empty}, "1. r — src/a.ts — (blank line)"},
		{dismissalEntry{file: file, ruleID: "r", lineText: &second, occurrence: &second}, "1. r — src/a.ts — 2/3#abc (2/3)"},
	} {
		if got := describeDismissal(folderDismissal{folder: folder, entry: test.entry}, 0); got != test.want {
			t.Errorf("%q, want %q", got, test.want)
		}
	}
}

func TestFileURIEscapesAsNodeDoes(t *testing.T) {
	name := filepath.Join(t.TempDir(), "SHORT~1 [a]{b}#%?^`|.ts")
	uri := fileURI(name)
	if !strings.HasSuffix(uri, "/SHORT%7E1%20%5Ba%5D%7Bb%7D%23%25%3F%5E%60%7C.ts") {
		t.Errorf("%s", uri)
	}
	if back, ok := filenameOf(uri); !ok || back != name {
		t.Errorf("round trip: %q", back)
	}
}
