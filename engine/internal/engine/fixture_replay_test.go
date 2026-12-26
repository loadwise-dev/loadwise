package engine

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestFixtureDoesNotSubstituteBuiltinForCustomAnalyzer(t *testing.T) {
	golden := &fixtureGolden{Config: fixtureConfig{
		CustomAnalyzers: []string{"performance"},
		Programs:        []fixtureProgramPlan{{Analyzers: []string{"performance"}}},
	}}
	_, err := replayScan(golden, newFixtureLayout(golden))
	var skipped unsupportedFixture
	if !errors.As(err, &skipped) || skipped.reason != "the test injects JavaScript analyzer callbacks for performance" {
		t.Fatalf("custom analyzer replay: %v", err)
	}
}

func TestFixtureRestoresSiblingSchemaOnVirtualDevice(t *testing.T) {
	layout := newFixtureLayout(&fixtureGolden{Root: "//./nul/vfs/1/project"})
	if got := layout.restore("/vfs/1/schema/store.prisma:5"); got != "//./nul/vfs/1/schema/store.prisma:5" {
		t.Fatal(got)
	}
}

func TestFixtureScanKeepsTheRecordedSchema(t *testing.T) {
	layout := newFixtureLayout(&fixtureGolden{Root: "/lw/root"})
	config := fixtureConfig{Snapshot: json.RawMessage(`{"version":1,"dialect":"postgres","tables":{}}`)}
	scan, err := fixtureScan(layout, newFixtureFS(map[string]string{}), config, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(scan.Snapshot) != string(config.Snapshot) || !scan.SQLParser {
		t.Fatalf("fixture SQL setup: snapshot %s, parser %v", scan.Snapshot, scan.SQLParser)
	}
}

func TestReplayedPolicyAnswersFromObservedCalls(t *testing.T) {
	layout := &fixtureLayout{original: "/lw/root", root: "/lw/root", cwd: "/checkout"}
	policy := map[string]json.RawMessage{
		"projectDirectory": json.RawMessage(`"/lw/root"`),
		"ruleOptions": json.RawMessage(`{"$function":"ruleOptions","calls":[` +
			`{"args":["orm-deep-offset","src/user.ts"],"result":{"maxOffset":500}},` +
			`{"args":["orm-deep-offset","src/other.ts"],"result":null,"returnedUndefined":true}]}`),
		"performanceRuleEnabled": json.RawMessage(`{"$function":"performanceRuleEnabled","calls":[` +
			`{"args":["list-query-overfetch","/lw/root/main.ts"],"result":false}]}`),
	}
	replayed, err := replayedPolicy(layout, policy)
	if err != nil {
		t.Fatal(err)
	}
	if replayed.String("projectDirectory") != "/lw/root" {
		t.Errorf("the data of the policy is lost: %q", replayed.String("projectDirectory"))
	}
	if options := replayed.RuleOptions("orm-deep-offset", "src/user.ts"); string(options["maxOffset"]) != "500" {
		t.Errorf("the recorded options were not replayed: %v", options)
	}
	if options := replayed.RuleOptions("orm-deep-offset", "src/other.ts"); options != nil {
		t.Errorf("an undefined result must stay undefined: %v", options)
	}
	if replayed.RuleOptions("another-rule", "src/user.ts") != nil {
		t.Error("a rule the test never asked about has no options")
	}
	if replayed.PerformanceRuleEnabled("list-query-overfetch", "/lw/root/main.ts") {
		t.Error("the recorded false answer was not replayed")
	}
	if !replayed.PerformanceRuleEnabled("js-fixed-regexp-in-loop", "/lw/root/main.ts") {
		t.Error("a rule the test never asked about stays enabled")
	}
	if !replayed.IsRuleEnabled("list-query-overfetch", "/lw/root/main.ts") {
		t.Error("a function the policy does not carry answers true")
	}
}

func TestReplayedPolicyRefusesAFunctionItCannotRead(t *testing.T) {
	layout := &fixtureLayout{original: "/lw/root", root: "/lw/root", cwd: "/checkout"}
	_, err := replayedPolicy(layout, map[string]json.RawMessage{"mystery": json.RawMessage(`{"$function":"mystery"}`)})
	if err == nil {
		t.Fatal("a policy function the rules do not read must be unsupported, not ignored")
	}
}

func TestMoveToComponentsRewritesScriptFiles(t *testing.T) {
	text := `{"file":"/p/pages/index.vue.loadwise-script.ts","trace":[{"file":"/p/App.svelte.loadwise-script.tsx"},{"file":"/p/a.ts"}]}`
	want := `{"file":"/p/pages/index.vue","trace":[{"file":"/p/App.svelte"},{"file":"/p/a.ts"}]}`
	if got := moveToComponents(text); got != want {
		t.Errorf("got %s", got)
	}
}

func TestFixtureLayoutKeepsTheRecordedWorkingDirectory(t *testing.T) {
	golden := &fixtureGolden{Root: `C:\proj\test\virtual-project`, Cwd: `C:\proj`}
	layout := newFixtureLayout(golden)
	if layout.cwd != "C:/proj" || layout.root != "C:/proj/test/virtual-project" {
		t.Errorf("cwd %q root %q", layout.cwd, layout.root)
	}
}

func TestFixtureLayoutPlacesAProjectRelativeName(t *testing.T) {
	golden := &fixtureGolden{Root: `\\.\nul\vfs\1\AI-Work\case\src`, Cwd: `C:\proj`, ReportedAs: "src/api.ts", Target: "api.ts"}
	layout := newFixtureLayout(golden)
	if layout.prefix != "src/" || layout.cwd != layout.root {
		t.Errorf("prefix %q cwd %q root %q", layout.prefix, layout.cwd, layout.root)
	}
	if got, want := layout.absolute("api.ts"), layout.root+"/src/api.ts"; got != want {
		t.Errorf("absolute: got %s want %s", got, want)
	}
}

func TestFixtureLayoutRelocatesToTheDirectoryOfAnAbsoluteReportedAs(t *testing.T) {
	golden := &fixtureGolden{Root: `C:\proj\test\virtual-project`, Cwd: `C:\proj`, ReportedAs: `\\.\nul\vfs\1\AI-Work\leak\main.ts`, Target: "main.ts"}
	layout := newFixtureLayout(golden)
	if !layout.relocated || layout.cwd != "C:/proj" {
		t.Errorf("relocated %v cwd %q", layout.relocated, layout.cwd)
	}
	relative, below := layout.belowRoot(golden.ReportedAs)
	if !below || relative != "main.ts" {
		t.Errorf("belowRoot: %q %v", relative, below)
	}
	if restored := layout.restore(`{"file":"` + layout.root + `/main.ts"}`); restored != `{"file":"\\\\.\\nul\\vfs\\1\\AI-Work\\leak\\main.ts"}` {
		t.Errorf("the test's own spelling of the name was not restored: %s", restored)
	}
}
