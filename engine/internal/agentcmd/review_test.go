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

func TestAnchoredReviewsInSiblingPackages(t *testing.T) {
	root := reviewProject(t, true, map[string]string{".git/HEAD": "ref: refs/heads/main\n", "outcomes.json": savedOutcome})
	for _, test := range []struct{ name, expected string }{
		{"first", `"saved": 1`}, {"second", `"saved": 1`}, {"first", `"saved": 0`}, {"second", `"saved": 0`},
	} {
		directory := filepath.Join(root, test.name)
		writeFiles(t, directory, map[string]string{
			"package.json": "{}", "src/a.ts": reviewedSource,
			"report.json": savedReport, "outcomes.json": savedOutcome,
		})
		t.Chdir(directory)
		code, stdout, stderr := agent("verify", "--save", "--outcomes", "outcomes.json", "report.json")
		if code != 0 || !strings.Contains(stdout, test.expected) {
			t.Fatalf("%s: %d %s %s", test.name, code, stdout, stderr)
		}
	}
	t.Chdir(root)
	code, history, stderr := agent("history", "rel")
	if code != 0 || !strings.Contains(history, `"file":"first/src/a.ts"`) || !strings.Contains(history, `"file":"second/src/a.ts"`) {
		t.Fatalf("history: %d %s %s", code, history, stderr)
	}
	writeFiles(t, root, map[string]string{"history.json": history})
	if code, stdout, stderr := agent("verify", "--outcomes", "outcomes.json", "history.json"); code != 2 || !strings.Contains(stderr, "conflicting locations") {
		t.Errorf("ambiguous history: %d %s %s", code, stdout, stderr)
	}
	if code, stdout, stderr := agent("verdicts", "list", "--json"); code != 0 || !strings.Contains(stdout, `"file":"first/src/a.ts"`) || !strings.Contains(stdout, `"file":"second/src/a.ts"`) {
		t.Errorf("verdicts: %d %s %s", code, stdout, stderr)
	}
	if code, stdout, stderr := agent("verdicts", "stats", "--json"); code != 0 || !strings.Contains(stdout, `"reviewed":2,"falsePositive":2`) {
		t.Errorf("stats: %d %s %s", code, stdout, stderr)
	}
}

func TestStaleReviewsKeepSiblingPackagesDistinct(t *testing.T) {
	staleReport := strings.Replace(savedReport, `"line":2`, `"line":2,"lineHash":"stale"`, 1)
	t.Run("changed line", func(t *testing.T) {
		checkStaleSiblingReviews(t, reviewedSource, staleReport)
	})
	t.Run("deleted line without captured hashes", func(t *testing.T) {
		checkStaleSiblingReviews(t, "export {};", savedReport)
	})
}

func checkStaleSiblingReviews(t *testing.T, source, report string) {
	t.Helper()
	root := reviewProject(t, true, map[string]string{".git/HEAD": "ref: refs/heads/main\n"})
	for _, name := range []string{"first", "second"} {
		directory := filepath.Join(root, name)
		writeFiles(t, directory, map[string]string{
			"package.json": "{}", "src/a.ts": source,
			"report.json": report, "outcomes.json": savedOutcome,
		})
		t.Chdir(directory)
		for _, expected := range []string{`"saved": 1`, `"saved": 0`} {
			code, stdout, stderr := agent("verify", "--save", "--outcomes", "outcomes.json", "report.json")
			if code != 0 || !strings.Contains(stdout, expected) || !strings.Contains(stderr, "changed since") {
				t.Fatalf("%s: %d %s %s", name, code, stdout, stderr)
			}
		}
	}
	t.Chdir(root)
	code, history, stderr := agent("history", "rel")
	if code != 0 || !strings.Contains(history, `"file":"first/src/a.ts"`) || !strings.Contains(history, `"file":"second/src/a.ts"`) ||
		strings.Contains(history, "lineHash") || strings.Contains(history, "contextHash") {
		t.Fatalf("history: %d %s %s", code, history, stderr)
	}
	writeFiles(t, root, map[string]string{"history.json": history, "outcomes.json": savedOutcome})
	if code, stdout, stderr := agent("verify", "--outcomes", "outcomes.json", "history.json"); code != 2 || !strings.Contains(stderr, "conflicting locations") {
		t.Errorf("one outcome cannot cover both packages: %d %s %s", code, stdout, stderr)
	}
	if code, stdout, stderr := agent("verdicts", "list", "--json"); code != 0 || strings.Contains(stdout, "0123456789ab") {
		t.Errorf("stale decisions must not suppress findings: %d %s %s", code, stdout, stderr)
	}
}

func TestNestedPackageUsesSharedVerdictRootForSuggestions(t *testing.T) {
	root := reviewProject(t, true, map[string]string{".git/HEAD": "ref: refs/heads/main\n"})
	app := filepath.Join(root, "packages", "app")
	const routes = "import { toTenantPath } from './urls';\n" +
		"res.redirect(toTenantPath(first));\nres.redirect(toTenantPath(second));\nres.redirect(toTenantPath(third));"
	const helper = "export const toTenantPath = (path: string) => '/tenant/' + encodeURIComponent(path);"
	writeFiles(t, app, map[string]string{
		"package.json": "{}", "src/routes.ts": routes, "src/urls.ts": helper,
		"packages/app/src/routes.ts": strings.Replace(routes, "./urls", "./decoy", 1),
		"packages/app/src/decoy.ts":  helper,
	})
	t.Chdir(app)
	var findings, outcomes []string
	for _, line := range []string{"2", "3", "4"} {
		id := `"id":"00000000000` + line + `"`
		findings = append(findings, `{`+id+`,"ruleId":"open-redirect","file":"src/routes.ts","line":`+line+`}`)
		outcomes = append(outcomes, `{`+id+`,"checker":"sec","status":"false-positive","evidence":"The helper returns a local tenant path."}`)
	}
	writeFiles(t, app, map[string]string{
		"report.json":   `{"checker":"sec","findings":[` + strings.Join(findings, ",") + `]}`,
		"outcomes.json": `{"outcomes":[` + strings.Join(outcomes, ",") + `]}`,
	})
	if code, stdout, stderr := agent("verify", "--save", "--outcomes", "outcomes.json", "report.json"); code != 0 || !strings.Contains(stdout, `"saved": 3`) {
		t.Fatalf("save: %d %s %s", code, stdout, stderr)
	}
	if code, stdout, stderr := agent("verdicts", "stats", "--json"); code != 0 || !strings.Contains(stdout, `"module":"./src/urls"`) || strings.Contains(stdout, "decoy") {
		t.Errorf("stats: %d %s %s", code, stdout, stderr)
	}
}

func TestReviewHistoryRebasesLegacyStores(t *testing.T) {
	root, state := project(t)
	writeFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	app := filepath.Join(root, "app")
	writeFile(t, filepath.Join(app, "package.json"), "{}")
	older := storeFolder(state, app, "")
	current := storeFolder(state, root, "")
	writeFile(t, filepath.Join(older, record("1", ".review.json")), `{"outcomes":[
		{"checker":"rel","id":"one","ruleId":"example","status":"verified","rootFile":"src/a.ts","file":"src/a.ts"},
		{"checker":"rel","id":"two","ruleId":"example","status":"verified","file":"src/b.ts"}]}`)
	writeFile(t, filepath.Join(current, record("2", ".review.json")), `{"outcomes":[
		{"checker":"rel","id":"one","ruleId":"example","status":"fixed","rootFile":"app/src/a.ts","file":"app/src/a.ts"},
		{"checker":"rel","id":"two","ruleId":"example","status":"fixed","rootFile":"app/src/b.ts","file":"app/src/b.ts"}]}`)
	t.Chdir(app)
	code, history, stderr := agent("history", "rel")
	if code != 0 || strings.Contains(history, "verified") || !strings.Contains(history, `"file":"src/a.ts"`) || !strings.Contains(history, `"file":"src/b.ts"`) {
		t.Errorf("history: %d %s %s", code, history, stderr)
	}
	if code, stdout, stderr := agent("verdicts", "stats", "--json"); code != 0 || !strings.Contains(stdout, `"reviewed":2`) || !strings.Contains(stdout, `"fixed":2`) {
		t.Errorf("stats: %d %s %s", code, stdout, stderr)
	}
}

func TestVerifyDistinguishesWorkspaceFiles(t *testing.T) {
	root := reviewProject(t, false, map[string]string{
		"packages/a/src/a.ts": reviewedSource,
		"packages/b/src/a.ts": reviewedSource,
		"outcomes.json":       savedOutcome,
	})
	first := filepath.Join(root, "packages", "a")
	second := filepath.Join(root, "packages", "b")
	run := func(directory string) string {
		return `{"directory":` + jsv.Quote(directory) + `,"applied":[],"pendingReview":[],"manual":[{"checker":"rel","id":"0123456789ab","ruleId":"json-parse-unguarded","file":"src/a.ts","line":2}]}`
	}
	scan := func(file string) string {
		return strings.Replace(savedReport, `"src/a.ts"`, jsv.Quote(file), 1)
	}
	event := func(directory string) string {
		return `{"version":1,"command":"check","cwd":` + jsv.Quote(directory) + `,"directory":` + jsv.Quote(directory) +
			`,"report":{"reliability":{"findings":[{"id":"0123456789ab","file":"src/a.ts","line":2}]}}}`
	}
	writeFiles(t, root, map[string]string{
		"history.json":  `{"enabled":true,"runs":[` + run(first) + `]}`,
		"both.json":     `{"enabled":true,"runs":[` + run(first) + "," + run(second) + `]}`,
		"a.json":        scan("packages/a/src/a.ts"),
		"b.json":        scan("packages/b/src/a.ts"),
		"event-a.json":  event(first),
		"event-b.json":  event(second),
		"absolute.json": scan(filepath.Join(first, "src", "a.ts")),
		"renamed.json":  scan("packages/old/src/a.ts"),
		"moved.json":    strings.Replace(scan("./packages/a/src/a.ts"), `"line":2`, `"line":12`, 1),
	})
	for _, reports := range [][]string{
		{"both.json"}, {"history.json", "b.json"}, {"b.json", "history.json"},
		{"a.json", "b.json"}, {"event-a.json", "event-b.json"}, {"a.json", "renamed.json", "b.json"},
	} {
		code, stdout, stderr := agent(append([]string{"verify", "--outcomes", "outcomes.json"}, reports...)...)
		if code != 2 || !strings.Contains(stderr, "conflicting files") {
			t.Errorf("%v: %d %s %s", reports, code, stdout, stderr)
		}
	}
	for _, reports := range [][]string{
		{"history.json", "absolute.json", "moved.json"}, {"event-a.json", "a.json"},
		{"renamed.json", "a.json"}, {"a.json", "renamed.json"},
	} {
		code, stdout, stderr := agent(append([]string{"verify", "--outcomes", "outcomes.json"}, reports...)...)
		if code != 0 || !strings.Contains(stdout, `"expected": 1`) {
			t.Errorf("%v: %d %s %s", reports, code, stdout, stderr)
		}
	}
}

func TestSaveHistoryUsesEachFixRunsDirectory(t *testing.T) {
	const nestedFile = "packages/app/src/a.ts"
	root := reviewProject(t, true, map[string]string{
		nestedFile:      reviewedSource,
		"src/a.ts":      "export const other = 1;\nexport const different = true;\n",
		"outcomes.json": savedOutcome,
	})
	app := filepath.Join(root, "packages", "app")
	for _, test := range []struct{ name, directory, file string }{
		{"bulk or maintainability", app, "src/a.ts"},
		{"direct checker from parent", filepath.Dir(root), filepath.Join(filepath.Base(root), nestedFile)},
		{"absolute finding", app, filepath.Join(root, nestedFile)},
		{"legacy receipt", "", nestedFile},
	} {
		directory := ""
		if test.directory != "" {
			directory = `"directory":` + jsv.Quote(test.directory) + ","
		}
		history := `{"enabled":true,"runs":[{` + directory + `"applied":[],"pendingReview":[],"manual":[` +
			`{"checker":"rel","id":"0123456789ab","ruleId":"json-parse-unguarded","line":2,"file":` + jsv.Quote(test.file) + `}]}]}`
		writeFiles(t, root, map[string]string{"history.json": history})
		if code, stdout, stderr := agent("verify", "--save", "--outcomes", "outcomes.json", "history.json"); code != 0 {
			t.Fatal(test.name, code, stdout, stderr)
		}
		if code, stdout, stderr := agent("verdicts", "list", "--json"); code != 0 || !strings.Contains(stdout, `"file":"`+nestedFile+`"`) {
			t.Error(test.name, code, stdout, stderr)
		}
	}
}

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
