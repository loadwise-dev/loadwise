package agentreview

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/ruledata"
)

func TestEveryReviewFirstRuleHasItsOwnCriteria(t *testing.T) {
	rules := ruledata.Policy().ReviewFirstRules
	if len(rules) == 0 {
		t.Fatal("no review-first rules read")
	}
	for _, rule := range rules {
		if _, own := ruleCriteria[rule]; !own {
			t.Error("no decision criteria of its own:", rule)
		}
	}
}

func TestTriageKeysMatchTheSchema(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "schema", "loadwise.triage.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	schema := parsed(t, string(raw)).(*jsv.Object)
	properties := schema.Object("properties")
	project := isolatedProject(t, map[string]string{"src/a.ts": numberedLines(30)})
	triage := build(t, `{"performance":{"skippedFiles":1,"findings":[{"id":"a","ruleId":"orm-deep-offset","file":"src/a.ts","line":3,"column":1,"message":"m"}]}}`,
		triageOptions{checkers: []string{"perf"}, fileBase: project})
	written := parsed(t, jsv.MustStringify(triage.value, 0)).(*jsv.Object)
	for _, member := range written.Members() {
		if !properties.Has(member.Key) {
			t.Error("unexpected triage key", member.Key)
		}
	}
	required, _ := schema.Array("required")
	for _, key := range required {
		if !written.Has(key.(string)) {
			t.Error("missing required triage key", key)
		}
	}
	findings, _ := written.Array("findings")
	itemProperties := properties.Object("findings").Object("items").Object("properties")
	for _, member := range findings[0].(*jsv.Object).Members() {
		if !itemProperties.Has(member.Key) {
			t.Error("unexpected triage item key", member.Key)
		}
	}
	if itemProperties.Object("excerpt").Object("properties").Object("withheld").Str("type") != "string" ||
		itemProperties.Object("lineHash").Str("type") != "string" || itemProperties.Object("contextHash").Str("type") != "string" ||
		properties.Object("modelSuggestions").Str("type") != "array" {
		t.Error("schema types")
	}
}

func TestTriageJudgesCurrentFindingsInOrder(t *testing.T) {
	project := isolatedProject(t, map[string]string{"src/a.ts": numberedLines(30)})
	hidden := jsv.Quote(ruledata.Policy().UnprovenRuleReason)
	finding := func(rule, line, extra string) string {
		return `{"id":"` + rule + `","ruleId":"` + rule + `","file":"src/a.ts","line":` + line + `,"message":"m"` + extra + `}`
	}
	report := `{"performance":{"findings":[` + finding("array-repeated-find", "12", `,"contextualReason":`+hidden) + `,` +
		finding("orm-deep-offset", "3", "") + `]},"reliability":{"findings":[` + finding("http-call-without-timeout", "20", "") + `,` +
		finding("floating-promise", "21", `,"contextualReason":"Analyzer reason"`) + `,` +
		finding("unbounded-promise-all", "22", `,"confidence":"confirmed"`) + `]},` +
		`"security":{"findings":[` + finding("open-redirect", "4", "") + `]},` +
		`"maintainability":{"findings":[` + finding("unused-import", "5", "") + `]},` +
		`"accessibility":{"findings":[` + finding("a11y-img-missing-alt", "7", "") + `]}}`
	all := []string{"perf", "rel", "maint", "sec", "a11y"}
	triage := build(t, report, triageOptions{checkers: all, fileBase: project, includeReviewFirst: true})
	want := "unbounded-promise-all,array-repeated-find,orm-deep-offset,http-call-without-timeout,unused-import,open-redirect,a11y-img-missing-alt"
	if got := ids(triage); got != want {
		t.Error(got)
	}
	text := formatTriage(triage)
	if !strings.Contains(text, "[perf] array-repeated-find array-repeated-find src/a.ts:12 (review-first)") {
		t.Error(text)
	}
	outcome := parsed(t, jsv.MustStringify(triage.value, 0)).(*jsv.Object).Object("outcome")
	statuses, _ := outcome.Array("statuses")
	if jsv.MustStringify(statuses, 0) != `["fixed","verified","intentional","false-positive","deferred"]` {
		t.Error(statuses)
	}
	for _, item := range triage.findings {
		excerpt := item.Object("excerpt")
		lines, _ := excerpt.Array("lines")
		start, _ := excerpt.Int("startLine")
		line, _ := item.Int("line")
		if start != max(1, line-8) || len(lines) != min(30, line+8)-start+1 ||
			item.Str("lineHash") != checkrun.HashVerdictLine(lines[line-start].(string)) {
			t.Error("excerpt", jsv.MustStringify(item, 0))
		}
		checklist, _ := item.Array("checklist")
		if len(checklist) != 3 || !strings.HasPrefix(checklist[1].(string), "Act on it when: ") ||
			!strings.HasPrefix(checklist[2].(string), "Not worth it when: ") {
			t.Error("checklist", checklist)
		}
	}
	without := build(t, report, triageOptions{checkers: all, fileBase: project})
	if strings.Contains(ids(without), "array-repeated-find") {
		t.Error("review-first finding without the option", ids(without))
	}
}

func TestTriageSkippedFiles(t *testing.T) {
	project := isolatedProject(t, map[string]string{})
	for _, test := range []struct{ name, report, incomplete, skipped, byChecker string }{
		{"counts and lists", `{"performance":{"findings":[],"skippedFiles":2},"reliability":{"findings":[],"skippedFiles":["src/broken.ts"]},"maintainability":{"findings":[],"skippedFiles":[]}}`,
			"perf,rel", "3", `{"perf":2,"rel":1}`},
		{"exemption beside a partial report", `{"performance":{"findings":[],"skippedFiles":5},"reliability":{"findings":[]},"maintainability":null,"_coverage":{"performance":{"status":"not-applicable","reason":"no-supported-sources"},"maintainability":{"status":"not-applicable","reason":"no-supported-sources"}}}`,
			"perf", "5", `{"perf":5}`},
		{"a null count", `{"performance":{"findings":[],"skippedFiles":null},"reliability":{"findings":[]},"maintainability":{"findings":[]}}`, "perf", "", ""},
		{"a fraction", `{"performance":{"findings":[],"skippedFiles":0.5},"reliability":{"findings":[]},"maintainability":{"findings":[]}}`, "perf", "", ""},
		{"coverage that is a list", `{"performance":{"findings":[]},"reliability":{"findings":[]},"maintainability":{"findings":[]},"_coverage":[]}`, "perf,rel,maint", "", ""},
	} {
		triage := build(t, test.report, triageOptions{checkers: []string{"perf", "rel", "maint"}, fileBase: project})
		value := parsed(t, jsv.MustStringify(triage.value, 0)).(*jsv.Object)
		skipped, byChecker := "", ""
		if value.Has("skippedFiles") {
			skipped = jsv.MustStringify(value.Get("skippedFiles"), 0)
		}
		if value.Has("skippedFilesByChecker") {
			byChecker = jsv.MustStringify(value.Get("skippedFilesByChecker"), 0)
		}
		if strings.Join(triage.incomplete, ",") != test.incomplete || skipped != test.skipped || byChecker != test.byChecker {
			t.Error(test.name, jsv.MustStringify(triage.value, 0))
		}
	}
}

func TestTriageNeverCopiesCredentials(t *testing.T) {
	token := "ghp_" + "A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8"
	project := isolatedProject(t, map[string]string{
		".env": "GITHUB_TOKEN=" + token + "\nOTHER=1\n",
		"src/a.ts": strings.Join([]string{"const before = 1;", "const client = connect('" + token + "');",
			"const apiKey = 'zq9-Synthetic-Value-77';", `const url = "https://admin:hunter2-synthetic@db.example.test/app";`,
			"const flagged = load(before);", "const conn = 'zq9-unusual';", ""}, "\n"),
	})
	report := `{"security":{"findings":[
		{"id":"secret","ruleId":"committed-secret","file":".env","line":1,"message":"m"},
		{"id":"shape","ruleId":"hardcoded-secret","file":"src/a.ts","line":6,"message":"m","contextualReason":"r"},
		{"id":"flagged","ruleId":"open-redirect","file":"src/a.ts","line":5,"message":"m"}]}}`
	triage := build(t, report, triageOptions{checkers: []string{"sec"}, fileBase: project, includeReviewFirst: true})
	written := jsv.MustStringify(triage.value, 0) + formatTriage(triage)
	for _, secret := range []string{"ghp_A1b2", "zq9-Synthetic", "hunter2-synthetic", "zq9-unusual"} {
		if strings.Contains(written, secret) {
			t.Error("credential copied:", secret)
		}
	}
	if got := ids(triage); got != "secret,flagged" {
		t.Fatal(got)
	}
	env := triage.findings[0].Object("excerpt")
	if lines, _ := env.Array("lines"); len(lines) != 0 || !strings.Contains(env.Str("withheld"), "withheld") {
		t.Error("env excerpt", jsv.MustStringify(env, 0))
	}
	lines, _ := triage.findings[1].Object("excerpt").Array("lines")
	if lines[0] != "const before = 1;" || lines[4] != "const flagged = load(before);" || lines[5] != redactedLine {
		t.Error(lines)
	}
}

func TestTriageTextReplacesControlCharacters(t *testing.T) {
	project := isolatedProject(t, map[string]string{"src/a.ts": numberedLines(5)})
	triage := build(t, `{"performance":{"findings":[{"id":"a","ruleId":"orm-deep-offset","file":"src/a.ts","line":3,"message":"Call \u001b[2J and \u202Etxt"}]}}`,
		triageOptions{checkers: []string{"perf"}, fileBase: project})
	if text := formatTriage(triage); !strings.Contains(text, "Call \uFFFD[2J and \uFFFDtxt") {
		t.Errorf("%q", text)
	}
}

func TestModelSuggestionsFromThisSessionAndShadowedNames(t *testing.T) {
	helper := "export function toTenantPath(target: string) { return target.trim(); }\n"
	source := "import { toTenantPath } from './lib/urls';\ndeclare const app: any;\napp.get('/a', (req: any, res: any) => {\n  const target = toTenantPath(req.query.next);\n  res.redirect(target);\n});"
	project := isolatedProject(t, map[string]string{"src/routes.ts": source, "src/lib/urls.ts": helper})
	var findings []string
	for _, line := range []string{"5", "105", "205"} {
		findings = append(findings, `{"id":"f`+line+`","ruleId":"open-redirect","file":"src/routes.ts","line":`+line+
			`,"message":"m","trace":[{"file":"src/routes.ts","line":4,"text":"t"}]}`)
	}
	report := `{"security":{"findings":[` + strings.Join(findings, ",") + `]}}`
	options := triageOptions{checkers: []string{"sec"}, fileBase: project, includeReviewFirst: true}
	if suggested := build(t, report, options).suggestions; len(suggested) != 0 {
		t.Error("suggested before any verdict", len(suggested))
	}
	options.falsePositiveIDs = map[string]bool{"f5": true, "f105": true, "f205": true}
	triage := build(t, report, options)
	if len(triage.suggestions) != 1 || !strings.Contains(formatTriage(triage), `"module": "./src/lib/urls"`) {
		t.Error(formatTriage(triage))
	}
	if _, err := os.Stat(filepath.Join(project, "loadwise.config.json")); err == nil {
		t.Error("the suggestion was applied")
	}

	lines := []string{"import { cleanup } from './lib/urls';", "declare const app: any;", "function unrelated() { const target = cleanup(); return target; }"}
	for _, index := range []string{"0", "1", "2"} {
		lines = append(lines, "function go"+index+"(res: any, target: string) { res.redirect(target); }")
	}
	for _, index := range []string{"0", "1", "2"} {
		lines = append(lines, "app.get('/s"+index+"', (req: any, res: any, cleanup: any) => res.redirect(cleanup(req.query.next)));")
	}
	shadowed := isolatedProject(t, map[string]string{"src/routes.ts": strings.Join(lines, "\n"), "src/lib/urls.ts": `export function cleanup() { return "/"; }` + "\n"})
	var verdicts []falsePositiveVerdict
	for line := 4; line <= 9; line++ {
		verdicts = append(verdicts, falsePositiveVerdict{"open-redirect", []traceSite{{filepath.Join(shadowed, "src", "routes.ts"), line}}})
	}
	if suggested, err := suggestModels(verdicts, shadowed); err != nil || len(suggested) != 0 {
		t.Error("a shadowed or unrelated name suggested a helper", len(suggested), err)
	}
}

// Saving reads each file once; every decision must still get the anchor it would get alone.
func TestSavedAnchorsAreThoseOfOneStatementPerLine(t *testing.T) {
	source := strings.Join([]string{"export function load(ids: string[]) {", "  const rows = fetchAll(", "    ids,", "    { limit: 10 },",
		"  );", "  return rows;", "}"}, "\r\n")
	oneLine := "function load() { return fetchAll(); }"
	project := isolatedProject(t, map[string]string{"src/load.ts": source, "component.vue": oneLine, "invalid.ts": "function {"})
	script := filepath.Join(project, "src", "load.ts")
	decision := func(file string, line, column int) *jsv.Object {
		object := jsv.NewObject(jsv.Member{Key: "file", Value: file}, jsv.Member{Key: "line", Value: float64(line)})
		if column > 0 {
			object.Set("column", float64(column))
		}
		return object
	}
	sites := [][2]int{{2, 3}, {3, 5}, {4, 7}, {6, 0}}
	var decisions []*jsv.Object
	for _, site := range sites {
		decisions = append(decisions, decision(script, site[0], site[1]))
	}
	decisions = append(decisions, decision(filepath.Join(project, "component.vue"), 1, 0), decision(filepath.Join(project, "invalid.ts"), 1, 0),
		decision(script, 99, 0))
	anchor := savedAnchorer(project, decisions)
	for index, site := range sites {
		location := checkrun.Location{File: script, Line: site[0]}
		if site[1] > 0 {
			location.Column = &sites[index][1]
		}
		alone := checkrun.Anchors([]checkrun.Location{location}, nil, true)[0].ContextFingerprint
		saved := anchor(project, decisions[index])
		if alone == nil || saved == nil || saved.Str("contextHash") != *alone || saved.Str("rootFile") != "src/load.ts" {
			t.Error(site, jsv.MustStringify(saved, 0))
		}
	}
	for _, unsupported := range decisions[len(sites) : len(sites)+2] {
		if saved := anchor(project, unsupported); saved == nil || saved.Str("lineHash") == "" || saved.Has("contextHash") {
			t.Error("line hash only", jsv.MustStringify(saved, 0))
		}
	}
	if saved := anchor(project, decisions[len(decisions)-1]); saved == nil || saved.Str("rootFile") != "src/load.ts" ||
		saved.Has("lineHash") || saved.Has("contextHash") {
		t.Error("a line past the end should keep only the file identity")
	}
	if anchor(project, decision(filepath.Join(project, "missing.ts"), 1, 1)) != nil {
		t.Error("missing files have no anchor")
	}

	// A second save reads the file again: an edit elsewhere keeps the line hash and changes the context.
	before := anchor(project, decisions[1])
	if err := os.WriteFile(script, []byte(strings.Replace(source, "function load", "function list", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	after := savedAnchorer(project, decisions[:4])(project, decisions[1])
	if after.Str("lineHash") != before.Str("lineHash") || after.Str("contextHash") == before.Str("contextHash") {
		t.Error("stale anchor", jsv.MustStringify(after, 0))
	}
}
