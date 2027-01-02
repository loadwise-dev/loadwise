package agentreview

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func isolatedProject(t *testing.T, files map[string]string) string {
	t.Helper()
	state := t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "LOCALAPPDATA", "XDG_STATE_HOME", "APPDATA"} {
		t.Setenv(name, state)
	}
	t.Setenv("LOADWISE_AGENT", "1")
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files["package.json"] = "{}"
	for name, text := range files {
		file := filepath.Join(project, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return project
}

func parsed(t *testing.T, text string) jsv.Value {
	t.Helper()
	value, err := jsv.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func numberedLines(count int) string {
	lines := make([]string, count)
	for index := range lines {
		lines[index] = "const line" + jsv.MustStringify(float64(index+1), 0) + " = 1;"
	}
	return strings.Join(lines, "\n")
}

func build(t *testing.T, report string, options triageOptions) *triageReport {
	t.Helper()
	triage, err := buildTriage(parsed(t, report), options)
	if err != nil {
		t.Fatal(err)
	}
	return triage
}

func ids(triage *triageReport) string {
	var listed []string
	for _, item := range triage.findings {
		listed = append(listed, item.Str("id"))
	}
	return strings.Join(listed, ",")
}

func TestTriageItems(t *testing.T) {
	project := isolatedProject(t, map[string]string{"src/a.ts": numberedLines(30), ".env": "A=1\n"})
	report := `{"performance":{"findings":[
		{"id":"b","ruleId":"json-parse-unguarded","file":"src/a.ts","line":12,"column":1,"message":"m\u001b[31m"},
		{"id":"first","ruleId":"large-module","file":"src/a.ts","line":2,"message":"m","confidence":"confirmed"},
		{"id":"env","ruleId":"large-module","file":".env","line":1,"message":"m"},
		{"id":"key","ruleId":"hardcoded-secret","file":"src/a.ts","line":14,"message":"m"},
		{"id":"contextual","ruleId":"large-module","file":"src/a.ts","line":3,"message":"m","contextualReason":"test file"}]}}`
	triage := build(t, report, triageOptions{checkers: []string{"perf"}, fileBase: project})
	if got := ids(triage); got != "first,b,env,key" {
		t.Fatal(got)
	}
	item := triage.findings[1]
	excerpt := item.Object("excerpt")
	lines, _ := excerpt.Array("lines")
	if start, _ := excerpt.Int("startLine"); start != 4 || len(lines) != 17 || lines[0] != "const line4 = 1;" || lines[10] != redactedLine {
		t.Error("excerpt", jsv.MustStringify(excerpt, 0))
	}
	if checklist, _ := item.Array("checklist"); len(checklist) != 3 {
		t.Error("checklist", checklist)
	}
	if item.Str("lineHash") == "" || item.Str("contextHash") == "" {
		t.Error("no fingerprint", jsv.MustStringify(item, 0))
	}
	for _, withheld := range triage.findings[2:] {
		if withheld.Object("excerpt").Str("withheld") == "" || withheld.Has("lineHash") || withheld.Has("contextHash") {
			t.Error("credential item", jsv.MustStringify(withheld, 0))
		}
	}
	if strings.ContainsRune(formatTriage(triage), '\x1b') {
		t.Error("control characters reach the terminal")
	}
}

func TestTriageCoverage(t *testing.T) {
	project := isolatedProject(t, map[string]string{})
	for _, test := range []struct {
		name, report, incomplete string
		skipped                  bool
	}{
		{name: "nothing to scan", report: `{"accessibility":null,"_coverage":{"accessibility":{"status":"not-applicable","reason":"no-frontend-sources"}}}`},
		{name: "missing", report: `{}`, incomplete: "a11y"},
		{name: "wrong exemption", report: `{"accessibility":null,"_coverage":{"accessibility":{"status":"not-applicable","reason":"no-supported-sources"}}}`, incomplete: "a11y"},
		{name: "partial", report: `{"accessibility":{"findings":[]},"_coverage":{"accessibility":{"status":"not-applicable","reason":"no-frontend-sources"}}}`, incomplete: "a11y"},
		{name: "bad count", report: `{"accessibility":{"findings":[],"skippedFiles":-1}}`, incomplete: "a11y"},
		{name: "bad coverage", report: `{"accessibility":{"findings":[]},"_coverage":1}`, incomplete: "a11y"},
		{name: "skipped", report: `{"accessibility":{"findings":[],"skippedFiles":2}}`, incomplete: "a11y", skipped: true},
	} {
		triage := build(t, test.report, triageOptions{checkers: []string{"a11y"}, fileBase: project})
		if strings.Join(triage.incomplete, ",") != test.incomplete || triage.value.Has("skippedFiles") != test.skipped {
			t.Error(test.name, jsv.MustStringify(triage.value, 0))
		}
	}
}

func TestTriageKeepsValidFindingsButMarksDroppedRowsIncomplete(t *testing.T) {
	project := isolatedProject(t, map[string]string{"src/a.ts": numberedLines(3)})
	report := `{"performance":{"findings":[
		{"ruleId":"array-repeated-find","file":"src/a.ts","line":1},
		{"id":"missing-file","ruleId":"array-repeated-find","line":2},
		{"id":"valid","ruleId":"array-repeated-find","file":"src/a.ts","line":3}
	]},"reliability":{"findings":[
		{"id":"invalid-line","ruleId":"floating-promise","file":"src/a.ts","line":-1}
	]}}`
	triage := build(t, report, triageOptions{checkers: []string{"perf", "rel"}, fileBase: project})
	if ids(triage) != "valid" || strings.Join(triage.incomplete, ",") != "perf,rel" {
		t.Error(ids(triage), triage.incomplete)
	}
}

func TestTriageSelectionAndRoots(t *testing.T) {
	if names, err := selectedCheckers(nil); err != nil || strings.Join(names, ",") != "perf,rel,maint,sec,a11y" {
		t.Error(names, err)
	}
	unknown := "perf, nope"
	if _, err := selectedCheckers(&unknown); err == nil || !strings.Contains(err.Error(), "Use perf, rel, maint, sec or a11y.") {
		t.Error(err)
	}
	if _, err := scopeArguments(true, true, nil); err == nil {
		t.Error("conflicting scopes accepted")
	}
	project := isolatedProject(t, map[string]string{"app/src/a.ts": numberedLines(3)})
	triage := build(t, `{"maintainability":{"findings":[{"id":"m","ruleId":"large-module","file":"src/a.ts","line":1,"message":"m"}]}}`,
		triageOptions{checkers: []string{"maint"}, fileBase: project, findingRoots: map[string]string{"maint": filepath.Join(project, "app")}})
	if len(triage.findings) != 1 || triage.findings[0].Str("file") != "app/src/a.ts" {
		t.Error(jsv.MustStringify(triage.value, 0))
	}
}

func TestEveryReviewFirstRuleHasCriteria(t *testing.T) {
	if criteriaFor("anything-query-in-loop", "perf") != queryInLoopCriteria || criteriaFor("x", "sec") != otherDefaultCriteria ||
		criteriaFor("x", "rel") != reliabilityDefaultCriteria || criteriaFor("floating-promise", "rel") == reliabilityDefaultCriteria {
		t.Error("wrong criteria")
	}
}

func TestModelSuggestions(t *testing.T) {
	routes := func(name string) string {
		lines := []string{"import { toTenantPath } from './lib/urls';", "import { other } from 'some-package';", "declare const app: any;"}
		for _, index := range []string{"0", "1", "2"} {
			lines = append(lines, "app.get('/a"+index+"', (req: any, res: any) => res.redirect("+name+"(req.query.next)));")
		}
		return strings.Join(lines, "\n")
	}
	verdicts := func(project string, rules ...string) []falsePositiveVerdict {
		var listed []falsePositiveVerdict
		for index, rule := range rules {
			listed = append(listed, falsePositiveVerdict{rule, []traceSite{{filepath.Join(project, "src", "routes.ts"), 4 + index}}})
		}
		return listed
	}
	helper := "export function toTenantPath(target: string) { return target.trim(); }\n"
	for _, test := range []struct {
		name, call string
		rules      []string
		suggested  int
	}{
		{"three through one helper", "toTenantPath", []string{"open-redirect", "open-redirect", "open-redirect"}, 1},
		{"package helper", "other", []string{"open-redirect", "open-redirect", "open-redirect"}, 0},
		{"two modelled", "toTenantPath", []string{"open-redirect", "open-redirect", "weak-hash"}, 0},
	} {
		project := isolatedProject(t, map[string]string{"src/routes.ts": routes(test.call), "src/lib/urls.ts": helper})
		suggestions, err := suggestModels(verdicts(project, test.rules...), project)
		if err != nil || len(suggestions) != test.suggested {
			t.Fatal(test.name, len(suggestions), err)
		}
		if test.suggested == 0 {
			continue
		}
		want := `{"group":"sanitizers","entry":{"module":"./src/lib/urls","export":"toTenantPath","kinds":["redirect"]},"verdicts":3,"ruleIds":["open-redirect"]}`
		if got := jsv.MustStringify(suggestions[0].value(), 0); got != want {
			t.Error(got)
		}
		if !slices.ContainsFunc(formatSuggestions(suggestions), func(line string) bool {
			return strings.Contains(line, "a suggestion to review; Loadwise never applies it")
		}) {
			t.Error("no suggestion text")
		}
	}
}
