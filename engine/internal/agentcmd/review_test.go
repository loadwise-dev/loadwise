package agentcmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func reviewProject(t *testing.T, agentSession bool, files map[string]string) string {
	t.Helper()
	state := t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "LOCALAPPDATA", "XDG_STATE_HOME", "APPDATA"} {
		t.Setenv(name, state)
	}
	setting := "0"
	if agentSession {
		setting = "1"
	}
	t.Setenv("LOADWISE_AGENT", setting)
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	files["package.json"] = "{}"
	writeFiles(t, project, files)
	return project
}

func writeFiles(t *testing.T, project string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		file := filepath.Join(project, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func agent(args ...string) (code int, stdout, stderr string) {
	var out, failures strings.Builder
	code = Run(args, &out, &failures)
	return code, out.String(), failures.String()
}

func TestVerifyReports(t *testing.T) {
	const reviewed = `{"checker":"perf","id":"a","status":"verified","evidence":"Read the caller."}`
	const finding = `{"id":"a","ruleId":"r","file":"src/a.ts","line":2}`
	directory := jsv.Quote(reviewProject(t, false, map[string]string{}))
	for _, test := range []struct {
		name, report, outcomes string
		code                   int
		contains               string
	}{
		{"standalone", `{"checker":"perf","findings":[` + finding + `]}`, reviewed, 0, `"complete": true`},
		{"missing outcome", `{"checker":"perf","findings":[` + finding + `]}`, ``, 1, `"expected": 1`},
		{"placeholder evidence", `{"checker":"perf","findings":[` + finding + `]}`, `{"checker":"perf","id":"a","status":"fixed","evidence":"ok"}`, 1, "Use a documented status"},
		{"duplicate", `{"checker":"perf","findings":[` + finding + `]}`, reviewed + "," + reviewed, 1, `"count": 2`},
		{"skipped files", `{"checker":"perf","findings":[` + finding + `],"skippedFiles":2}`, reviewed, 1, `"unavailable": [`},
		{"unlabelled", `{"findings":[` + finding + `]}`, reviewed, 2, "needs --checker"},
		{"conflicting", `{"checker":"perf","findings":[` + finding + `,{"id":"a","line":3}]}`, reviewed, 2, "conflicting locations"},
		{"not applicable", `{"maintainability":null,"performance":{"findings":[` + finding + `]},"_coverage":{"maintainability":{"status":"not-applicable","reason":"no-supported-sources"}}}`, reviewed, 0, `"notApplicable"`},
		{"left out without a config", `{"performance":{"findings":[]},"_coverage":{"performance":{"status":"incomplete","reason":"no-source-config"}}}`, ``, 1, `"unavailable": [`},
		{"bad coverage", `{"performance":{"findings":[]},"_coverage":{"performance":{"status":"incomplete","exitCode":1}}}`, reviewed, 2, "invalid coverage"},
		{"direct fix", `{"applied":["a"],"alreadyApplied":[],"failed":[]}`, reviewed, 2, "direct checker fix"},
		{"history disabled", `{"enabled":false,"runs":[],"reviews":[` + finding + `]}`, reviewed, 2, "history being disabled"},
		{"triage", `{"version":1,"checkers":["perf"],"incompleteCheckers":[],"findings":[{"checker":"perf","id":"a"}]}`, reviewed, 0, `"complete": true`},
		{"triage empty selection", `{"version":1,"checkers":[],"incompleteCheckers":[],"findings":[]}`, ``, 2, "invalid checker selection"},
		{"saved event failed", `{"version":1,"command":"check","directory":` + directory + `,"report":{"checker":"perf","findings":[` + finding + `]},"exitCode":2}`, reviewed, 1, `"unavailable": [`},
		{"saved event invalid", `{"version":1,"command":"check","directory":"relative","report":{}}`, reviewed, 2, "invalid saved review event"},
		{"not a report", `[1]`, reviewed, 2, "must be a report object"},
		{"not JSON", `{`, reviewed, 2, "Invalid JSON in report.json."},
	} {
		writeFiles(t, ".", map[string]string{"report.json": test.report, "outcomes.json": `{"outcomes":[` + test.outcomes + `]}`})
		code, stdout, stderr := agent("verify", "--outcomes", "outcomes.json", "report.json")
		if code != test.code || !strings.Contains(stdout+stderr, test.contains) {
			t.Error(test.name, code, stdout, stderr)
		}
	}
	for _, args := range [][]string{{"verify"}, {"verify", "--checker", "x", "--outcomes", "outcomes.json", "report.json"},
		{"verify", "--outcomes", "absent.json", "report.json"}, {"verdicts", "nope"}, {"triage", "a", "b"}} {
		if code, _, stderr := agent(args...); code != 2 || strings.Contains(stderr, "Unexpected Loadwise error") {
			t.Error(args, code, stderr)
		}
	}
	if code, stdout, _ := agent("verdicts"); code != 2 || !strings.HasPrefix(stdout, "Usage:") {
		t.Error("bare verdicts", code, stdout)
	}
}

const reviewedSource = "export async function first(ids: string[]) {\n  return JSON.parse(ids[0]);\n}\n"

const savedReport = `{"checker":"rel","findings":[{"id":"0123456789ab","ruleId":"json-parse-unguarded","file":"src/a.ts","line":2,"column":10}]}`

const savedOutcome = `{"outcomes":[{"checker":"rel","id":"0123456789ab","status":"false-positive","evidence":" The caller validates it. "}]}`

func TestSaveListAndRevokeVerdicts(t *testing.T) {
	reviewProject(t, true, map[string]string{"src/a.ts": reviewedSource, "report.json": savedReport, "outcomes.json": savedOutcome})
	save := []string{"verify", "--save", "--outcomes", "outcomes.json", "report.json"}
	for attempt, saved := range []string{`"saved": 1`, `"saved": 0`} {
		if code, stdout, stderr := agent(save...); code != 0 || !strings.Contains(stdout, saved) {
			t.Fatal(attempt, code, stdout, stderr)
		}
	}
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"verdicts", "list"}, "0123456789ab json-parse-unguarded src/a.ts:2 (false-positive)\n  The caller validates it.\n1 verdict(s)."},
		{[]string{"verdicts", "list", "--json"}, `{"verdicts":[{"id":"0123456789ab","checker":"rel","ruleId":"json-parse-unguarded","file":"src/a.ts","line":2,"status":"false-positive","evidence":"The caller validates it."}]}`},
		{[]string{"verdicts", "list", "--rule", "other"}, "No remembered verdicts."},
		{[]string{"verdicts", "stats"}, "json-parse-unguarded  n=1  false-positive 100% (1 fp, 0 intentional, 0 fixed, 0 verified)"},
		{[]string{"verdicts", "stats", "--json"}, `"falsePositiveRate":1`},
		{[]string{"verdicts", "revoke", "0123456789ab"}, `{"revoked":1}`},
		{[]string{"verdicts", "list"}, "No remembered verdicts."},
	} {
		if code, stdout, stderr := agent(test.args...); code != 0 || !strings.Contains(stdout, test.want) {
			t.Error(test.args, code, stdout, stderr)
		}
	}
}

func TestSaveNeedsHistoryAndUnchangedCode(t *testing.T) {
	reviewProject(t, false, map[string]string{"src/a.ts": reviewedSource, "report.json": savedReport, "outcomes.json": savedOutcome})
	save := []string{"verify", "--save", "--outcomes", "outcomes.json", "report.json"}
	if code, _, stderr := agent(save...); code != 2 || !strings.HasPrefix(stderr, "Initialize local review history") || strings.Contains(stderr, "Unexpected") {
		t.Fatal(code, stderr)
	}
	t.Setenv("LOADWISE_AGENT", "1")
	writeFiles(t, ".", map[string]string{"report.json": strings.Replace(savedReport, `"line":2`, `"line":2,"lineHash":"000000000000"`, 1)})
	code, stdout, stderr := agent(save...)
	if code != 0 || !strings.Contains(stdout, `"saved": 1`) || !strings.Contains(stderr, "Not remembering rel/0123456789ab: src/a.ts:2 changed") {
		t.Fatal(code, stdout, stderr)
	}
	if _, listed, _ := agent("verdicts", "list"); listed != "No remembered verdicts.\n" {
		t.Error(listed)
	}
}
