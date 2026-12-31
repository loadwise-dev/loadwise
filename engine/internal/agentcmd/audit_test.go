package agentcmd

import (
	"strings"
	"testing"
)

func TestVerifyPrefersTheCurrentLocation(t *testing.T) {
	reviewProject(t, false, map[string]string{
		"outcomes.json": `{"outcomes":[]}`,
		"current.json":  `{"performance":{"findings":[{"id":"a","ruleId":"example","file":"view.vue","line":3,"column":4}]}}`,
		"history.json":  `{"enabled":true,"runs":[],"reviews":[{"id":"a","checker":"perf","ruleId":"example","file":"view.vue","line":2,"column":5,"lineHash":"old","contextHash":"old"}]}`,
	})
	for _, order := range [][]string{{"history.json", "current.json"}, {"current.json", "history.json"}} {
		code, stdout, stderr := agent(append([]string{"verify", "--outcomes", "outcomes.json"}, order...)...)
		if code != 1 || !strings.Contains(stdout, `"line": 3`) || strings.Contains(stdout, `"line": 2`) || strings.Contains(stdout, `"old"`) {
			t.Error(order, code, stdout, stderr)
		}
	}
}

func TestVerifyTriageSkipsAndMetadata(t *testing.T) {
	reviewProject(t, false, map[string]string{"outcomes.json": `{"outcomes":[]}`})
	run := func(report string) (int, string, string) {
		writeFiles(t, ".", map[string]string{"triage.json": report})
		return agent("verify", "--outcomes", "outcomes.json", "triage.json")
	}
	const triage = `{"checkers":["perf","rel","maint"],"findings":[],"incompleteCheckers":["perf","rel"],"skippedFiles":3`
	listed := func(stdout string) string {
		var names []string
		for _, name := range []string{"perf", "rel", "maint"} {
			if strings.Contains(stdout, `"checker": "`+name+`"`) {
				names = append(names, name)
			}
		}
		return strings.Join(names, ",")
	}
	for _, test := range []struct {
		byChecker, want string
		code            int
	}{
		{`,"skippedFilesByChecker":{"perf":2,"rel":1}}`, "perf,rel", 1},
		{`}`, "perf,rel,maint", 1},
		{`,"skippedFilesByChecker":{"perf":2}}`, "inconsistent skipped file counts", 2},
		{`,"skippedFilesByChecker":{"maint":3}}`, "invalid skipped file counts", 2},
	} {
		code, stdout, stderr := run(triage + test.byChecker)
		if code != test.code || (code == 1 && listed(stdout) != test.want) || (code == 2 && !strings.Contains(stderr, test.want)) {
			t.Error(test.byChecker, code, stdout, stderr)
		}
	}
	const finding = `"findings":[{"id":"a","checker":"perf"}]}`
	for _, selection := range []string{`"checkers":["perf"],`, `"incompleteCheckers":["perf"],`, `"skippedFilesByChecker":{"perf":2},`,
		`"checkers":["perf"],"incompleteCheckers":"perf",`, `"version":2,"checkers":["perf"],"incompleteCheckers":[],`} {
		code, _, stderr := run("{" + selection + finding)
		if code != 2 || !strings.Contains(stderr, "must be an array") && !strings.Contains(stderr, "unsupported triage report version") {
			t.Error(selection, code, stderr)
		}
	}
}

func TestVerdictSelectionsAndOutput(t *testing.T) {
	reviewProject(t, true, map[string]string{
		"src/a.ts": "one();\ntwo();\nthree();\nfour();\n",
		"report.json": `{"checker":"perf","findings":[
			{"id":"a1","ruleId":"array-repeated-find","file":"src/a.ts","line":1},
			{"id":"a2","ruleId":"open-redirect","file":"src/a.ts","line":2},
			{"id":"a3","ruleId":"array-repeated-find","file":"src/a.ts","line":3}]}`,
		"outcomes.json": `{"outcomes":[
			{"checker":"perf","id":"a1","status":"false-positive","evidence":"a\u001b]0;x is fine"},
			{"checker":"perf","id":"a2","status":"intentional","evidence":"It is intended."},
			{"checker":"perf","id":"a3","status":"verified","evidence":"It was real."}]}`,
	})
	if code, _, stderr := agent("verify", "--save", "--outcomes", "outcomes.json", "report.json"); code != 0 {
		t.Fatal(code, stderr)
	}
	for _, test := range []struct {
		args       []string
		want, deny string
	}{
		{[]string{"verdicts", "list"}, "a\uFFFD]0;x is fine", "\x1b"},
		{[]string{"verdicts", "list", "--rule", "open-redirect"}, "1 verdict(s). Revoke one with: loadwise agent verdicts revoke <id>", "a1 "},
		{[]string{"verdicts", "stats"}, "array-repeated-find  n=2  false-positive 50%", "\x1b"},
		{[]string{"verdicts", "revoke", "missing"}, `{"revoked":0}`, "1}"},
		{[]string{"verdicts", "revoke", "--rule", "open-redirect"}, `{"revoked":1}`, "0}"},
		{[]string{"verdicts", "--help"}, "Usage: loadwise agent verdicts list", "revoked"},
	} {
		code, stdout, stderr := agent(test.args...)
		if code != 0 || !strings.Contains(stdout, test.want) || strings.Contains(stdout, test.deny) {
			t.Error(test.args, code, stdout, stderr)
		}
	}
	for _, args := range [][]string{{"verdicts", "revoke", ""}, {"verdicts", "revoke", "--rule", ""}, {"forget", "--rule", ""}, {"forget", "--file", ""}} {
		if code, stdout, _ := agent(args...); code == 0 && !strings.Contains(stdout, `{"revoked":0}`) && !strings.Contains(stdout, `0 `) {
			t.Error("an empty selector matched", args, stdout)
		}
	}
	if code, stdout, _ := agent("verdicts", "list"); code != 0 || !strings.Contains(stdout, "a1 ") {
		t.Error("an empty selector removed a verdict", stdout)
	}
}

func TestUnexpectedInitFailureSendsTheOptedInReport(t *testing.T) {
	reviewProject(t, false, map[string]string{"AGENTS.md/keep": ""})
	sent := 0
	previous := SendCrashReport
	t.Cleanup(func() { SendCrashReport = previous })
	SendCrashReport = func([]string) bool { sent++; return true }
	for _, test := range []struct {
		setting, want string
		sent          int
	}{
		{"0", "Unexpected Loadwise error.", 0},
		{"1", "Sent a crash report with Loadwise diagnostic metadata.", 1},
	} {
		sent = 0
		t.Setenv("LOADWISE_CRASH_REPORTS", test.setting)
		t.Setenv("LOADWISE_SENTRY_DSN", "")
		code, _, stderr := agent("init")
		if code != 2 || sent != test.sent || !strings.Contains(stderr, test.want) {
			t.Error(test.setting, code, sent, stderr)
		}
	}
}
