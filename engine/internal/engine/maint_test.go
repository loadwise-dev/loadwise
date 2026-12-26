package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

func TestMaintScanKind(t *testing.T) {
	root := t.TempDir()
	for file, source := range map[string]string{"app.ts": "export const app = 1;", "ignored.ts": "const broken =", "other.py": "print(1)"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	payload := map[string]any{
		"root":      root,
		"languages": map[string]string{".py": "Python"},
		"inventory": []string{"app.ts", "other.py"},
		"policy": map[string]any{
			"ignored": map[string]bool{"ignored.ts": true},
			"limits":  map[string]int{"largeModuleLines": 600, "largeClassMembers": 30, "longParameterCount": 5},
		},
		"options":  map[string]any{"inScope": map[string]bool{"other.py": true}},
		"polyglot": map[string]any{"findings": []any{map[string]any{"file": "other.py", "line": 1, "column": 1, "message": "example", "ruleId": "example"}}},
	}
	run := func() protocol.Reply {
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		return runReplies(t, &protocol.Request{Version: protocol.Version, CurrentDirectory: root,
			Scans: []protocol.ScanRequest{{Kind: "maint", Payload: encoded}}})[1]
	}
	reply := run()
	if reply.Kind != "scan" {
		t.Fatalf("%+v", reply)
	}
	var result struct {
		Mode                                           string
		DiscoveredFiles, ScannedFiles, DependencyFiles int
		LanguageCounts                                 map[string]int
		Findings                                       []struct{ RuleID string }
	}
	if err := json.Unmarshal(reply.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Mode != "source" || result.DiscoveredFiles != 1 || result.ScannedFiles != 1 || result.DependencyFiles != 0 || result.LanguageCounts["Python"] != 1 || len(result.Findings) == 0 || result.Findings[0].RuleID != "example" {
		t.Fatalf("unexpected maint result: %s", reply.Result)
	}

	payload["changedFiles"] = []string{"other.py"}
	payload["options"] = map[string]any{"mayEnableRule": map[string]bool{"dependency-cycle": true, "unused-export": true}}
	changed := run()
	var report struct {
		ScannedFiles               int
		PartialRules, SkippedRules []string
	}
	if changed.Kind != "scan" || json.Unmarshal(changed.Result, &report) != nil || report.ScannedFiles != 1 || strings.Join(report.PartialRules, ",") != "dependency-cycle" || strings.Join(report.SkippedRules, ",") != "unused-export" {
		t.Fatalf("changed source coverage: %+v %s", changed, changed.Result)
	}
	payload["inventory"] = []string{"removed.ts"}
	if reply := run(); reply.Kind != "error" || !strings.Contains(reply.Message, "inventory changed") {
		t.Fatalf("stale inputs: %+v", reply)
	}
}

func TestMaintSkipsBrokenConfig(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{"app.ts": "export const app = 1;", "tsconfig.json": "{ unfinished"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	expected := "Invalid compiler configuration " + filepath.Join(root, "tsconfig.json") + ": '}' expected."
	for _, changed := range [][]string{nil, {"app.ts"}} {
		payload, err := json.Marshal(protocol.MaintRequest{
			Root: root, Inventory: []string{"app.ts", "tsconfig.json"}, ChangedFiles: changed,
		})
		if err != nil {
			t.Fatal(err)
		}
		replies := runReplies(t, &protocol.Request{
			Version: protocol.Version, CurrentDirectory: root,
			Scans: []protocol.ScanRequest{{Kind: "maint", Payload: payload}},
		})
		reply := replies[1]
		var report struct {
			SkippedFiles []protocol.SkippedFile
		}
		if reply.Kind != "scan" || json.Unmarshal(reply.Result, &report) != nil ||
			!slices.Equal(report.SkippedFiles, []protocol.SkippedFile{{File: "tsconfig.json", Reason: expected}}) {
			t.Fatalf("changed %v: expected the config listed as skipped with %q, got %+v", changed, expected, reply)
		}
	}
}

func TestMaintMissingBaseNoteMatchesNode(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{
		"app.ts":        "export const app = 1;",
		"tsconfig.json": `{"extends":"@example/tsconfig/base.json"}`,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	payload, err := json.Marshal(protocol.MaintRequest{Root: root, Inventory: []string{"app.ts", "tsconfig.json"}})
	if err != nil {
		t.Fatal(err)
	}
	replies := runReplies(t, &protocol.Request{
		Version: protocol.Version, CurrentDirectory: root,
		Scans: []protocol.ScanRequest{{Kind: "maint", Payload: payload}},
	})
	const expected = "Note: File '@example/tsconfig/base.json' not found. Checked with this config's own settings until it is installed."
	reply := replies[1]
	if reply.Kind != "scan" || len(reply.Notes) != 1 || reply.Notes[0].Line != expected {
		t.Fatalf("expected one note %q, got %+v", expected, reply)
	}
}

func TestMaintPolyglotFindingPreservesOrder(t *testing.T) {
	raw := json.RawMessage(`{"file":"other.py","line":2,"column":3,"ruleId":"duplicate-implementation","message":"duplicate","contextualReason":null,"related":[{"file":"one.py","line":4,"column":7}],"metadata":{"z":1,"a":2}}`)
	finding, err := polyglotFinding(raw)
	if err != nil {
		t.Fatal(err)
	}
	if finding.File() != "other.py" || finding.Line() != 2 || finding.Column() != 3 {
		t.Fatal("missing polyglot location")
	}
	encoded, err := json.Marshal(finding)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != string(raw) {
		t.Fatalf("polyglot finding changed: %s", encoded)
	}
}

func TestMaintPolyglotNumericPosition(t *testing.T) {
	finding, err := polyglotFinding(json.RawMessage(`{"line":3.0,"column":4}`))
	if err != nil || finding.Line() != 3 {
		t.Fatalf("position: %+v %v", finding, err)
	}
}

func TestMaintSourceGatesAndSkipNotes(t *testing.T) {
	root := t.TempDir()
	write := func(file, source string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, file), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(inventory []string, ignored map[string]bool) protocol.Reply {
		t.Helper()
		request := protocol.MaintRequest{Root: root, Inventory: inventory}
		request.Options.IndexIdentifiers = true
		request.Policy.Ignored = ignored
		request.Policy.Limits.LargeClassMembers = 30
		request.Policy.Limits.LargeModuleLines = 600
		request.Policy.Limits.LongParameterCount = 5
		encoded, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		return runReplies(t, &protocol.Request{Version: protocol.Version, CurrentDirectory: root, Scans: []protocol.ScanRequest{{Kind: "maint", Payload: encoded}}})[1]
	}
	write("package.json", `{"name":"sample"}`)
	if empty := run([]string{"package.json"}, nil); empty.Kind != "error" || !strings.Contains(empty.Message, "No supported source files") {
		t.Fatalf("empty project: %+v", empty)
	}
	write("broken.ts", "const x = ;")
	ignored := run([]string{"package.json"}, map[string]bool{"broken.ts": true})
	if ignored.Kind != "scan" || !strings.Contains(string(ignored.Result), `"ignoredAllSources":true`) {
		t.Fatalf("ignored project: %+v %s", ignored, ignored.Result)
	}
	inventory := []string{"broken.ts", "package.json"}
	public := run(inventory, nil)
	var result struct {
		IdentifierIndex json.RawMessage
		SkippedFiles    []struct{ File, Reason string }
	}
	if public.Kind != "scan" || json.Unmarshal(public.Result, &result) != nil || result.IdentifierIndex != nil || len(result.SkippedFiles) != 1 || result.SkippedFiles[0].File != "broken.ts" {
		t.Fatalf("public package: %+v %s", public, public.Result)
	}
	reason := result.SkippedFiles[0].Reason
	found := false
	for _, note := range public.Notes {
		if strings.Contains(note.Line, "broken.ts:"+reason+" Skipped that file, which does not parse.") {
			found = true
		}
	}
	if !found || !strings.Contains(reason, "Expression expected") {
		t.Fatalf("diagnostic: %q notes: %+v", reason, public.Notes)
	}
	write("package.json", `{"private":true}`)
	private := run(inventory, nil)
	if private.Kind != "scan" || !strings.Contains(string(private.Result), `"identifierIndex":`) {
		t.Fatalf("private package: %+v %s", private, private.Result)
	}
}

func TestMaintPolicyAnalysisLimits(t *testing.T) {
	var request protocol.MaintRequest
	if err := json.Unmarshal([]byte(`{"policy":{"limits":{"largeClassMembers":30,"maxDepth":2,"maxComplexity":3},"limitsFor":{"src/override.ts":{"maxDepth":5}}}}`), &request); err != nil {
		t.Fatal(err)
	}
	policy := maintPolicy(request.Policy)
	defaults := policy.LimitsFor("src/ordinary.ts")
	override := policy.LimitsFor("src/override.ts")
	if defaults.LargeClassMembers != 30 || defaults.MaxDepth == nil || *defaults.MaxDepth != 2 || defaults.MaxComplexity == nil || *defaults.MaxComplexity != 3 || override.MaxDepth == nil || *override.MaxDepth != 5 {
		t.Fatalf("unexpected analysis limits: %+v %+v", defaults, override)
	}
}
