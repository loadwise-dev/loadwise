package text

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

// testdata/reference.json holds outputs of the reference JavaScript (NO_COLOR) for branches the recordings do not
// reach: monorepo package groups, baselines, changed-lines reports, create-file fixes, measured impacts and control
// characters.
func loadReference(t *testing.T) *jsv.Object {
	t.Helper()
	raw, err := os.ReadFile("testdata/reference.json")
	if err != nil {
		t.Fatal(err)
	}
	value, err := jsv.Parse(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	return objectOf(value)
}

func TestFindingGroupsUseRootOnlyAsFallback(t *testing.T) {
	report, err := jsv.Parse(`{
		"packages":[{"name":"root","directory":"."},{"name":"child","directory":"a"}],
		"findings":[{"file":"a/index.ts"},{"file":"about.ts"}]
	}`)
	if err != nil {
		t.Fatal(err)
	}
	result := objectOf(report)
	findings := findingsOf(result)
	groups := findingGroups(result.Get("packages"), findings)
	want := []findingGroup{
		{title: "root (.)", findings: findings[1:]},
		{title: "child (a)", findings: findings[:1]},
	}
	if !reflect.DeepEqual(groups, want) {
		t.Fatalf("groups = %+v, want %+v", groups, want)
	}
}

func TestFindingsPrintOnlyAvailablePositionsAndActions(t *testing.T) {
	report, err := jsv.Parse(`{"findings":[
		{"ruleId":"other","message":"Review."},
		{"ruleId":"example","message":"Review.","file":"one.ts","column":2,"fix":{"changes":[],"requiresReview":true}},
		{"ruleId":"example","message":"Review.","file":"two.ts","line":5,"id":"abc","fix":{"changes":[],"requiresReview":true}},
		{"ruleId":"example","message":"Review.","file":"three.ts","line":8,"column":4},
		{"ruleId":"example","message":"Review.","id":"def"}
	]}`)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	printFindings(findingsOf(objectOf(report)), "npx loadwise perf", func(line string) { lines = append(lines, line) })
	want := []string{
		"Project [other]: Review.",
		"[example]: Review. (4 findings)",
		"  one.ts",
		"  two.ts:5 #abc",
		"    After individual review: npx loadwise perf --fix --only abc",
		"  three.ts:8:4",
		"  Project #def",
	}
	if !reflect.DeepEqual(lines, want) {
		t.Errorf("printed %q, want %q", lines, want)
	}
}

func TestReferenceSourceReports(t *testing.T) {
	reference := loadReference(t)
	for _, name := range []string{"packages-contextual-baseline", "plain-notes", "empty-packages"} {
		t.Run(name, func(t *testing.T) {
			testCase := objectOf(reference.Get(name))
			values := objectOf(testCase.Get("values"))
			fixCommand, _ := values.Get("fixCommand").(string)
			failOn, _ := values.Get("fail-on").(string)
			options := SourceOptions{
				Format:            "text",
				FixCommand:        fixCommand,
				FailOn:            failOn,
				IncludeContextual: truthy(values, "include-contextual"),
				Baseline:          BaselineFromObject(testCase.Get("baseline")),
			}
			got, signals := SourcePillarOutput(objectOf(testCase.Get("result")), options)
			if want := jsString(testCase.Get("stdout")); got != want {
				t.Errorf("output differs\n%s", firstDifference(got, want))
			}
			if !signals.Text || signals.FindingCount != len(findingsOf(objectOf(testCase.Get("result")))) {
				t.Errorf("signals = %+v", signals)
			}
		})
	}
}

func TestReferenceChangedLines(t *testing.T) {
	reference := loadReference(t)
	changed := objectOf(reference.Get("changed"))
	result := jsv.NewObject(jsv.Member{Key: "findings", Value: changed.Get("findings")})
	got, _ := SourcePillarOutput(result, SourceOptions{
		Format: "text", ChangedLines: true, FixCommand: jsString(changed.Get("fixCommand")),
	})
	// The reference predates the individual review warning for this single marked fix.
	const reviewedCommand = "  fix:     npx loadwise perf -p . --id bbbbbbbbbbbb\n"
	before, after, found := strings.Cut(jsString(changed.Get("stdout")), reviewedCommand)
	if !found {
		t.Fatal("missing review-marked command in changed-lines reference")
	}
	// Both recorded reports contain blocking findings without an available edit.
	manualSummary := func(text string) string {
		return strings.Replace(text, "Apply fixes, then", "Resolve the findings, then", 1)
	}
	want := before + "  Review this fix individually before applying it.\n" + reviewedCommand + manualSummary(after) +
		"1 finding(s) are warnings and do not affect the exit code.\n"
	if got != want {
		t.Errorf("source changed-lines output differs\n%s", firstDifference(got, want))
	}

	maint := objectOf(reference.Get("maint-changed"))
	staged := MaintValues{Staged: true}
	if command := MaintFixCommand("", staged, true); command != jsString(maint.Get("fixCommand")) {
		t.Fatalf("MaintFixCommand = %q", command)
	}
	report := jsv.NewObject(jsv.Member{Key: "findings", Value: maint.Get("findings")})
	got, _ = MaintOutput(report, MaintOptions{Format: "text", ChangedLines: true, Values: staged, Windows: true})
	if want := manualSummary(jsString(maint.Get("stdout"))); got != want {
		t.Errorf("maintainability changed-lines output differs\n%s", firstDifference(got, want))
	}
}

func TestReferenceCheckText(t *testing.T) {
	testCase := objectOf(loadReference(t).Get("check-text"))
	columns, _ := testCase.Int("columns")
	got := FormatCheckText(jsString(testCase.Get("text")), columns, jsString(testCase.Get("title")))
	if want := jsString(testCase.Get("stdout")); got != want {
		t.Errorf("FormatCheckText differs\n%s", firstDifference(got, want))
	}
}

func TestReferenceFixTerminal(t *testing.T) {
	reference := loadReference(t)
	diffs := objectOf(reference.Get("diffs"))
	wantLines, _ := diffs.Array("lines")
	pairs, _ := diffs.Array("diffs")
	for index, item := range pairs {
		pair := item.([]any)
		got := DiffLines(pair[0].(string), pair[1].(string))
		if want := stringList(wantLines[index]); !reflect.DeepEqual(got, want) {
			t.Errorf("DiffLines(%q, %q) = %q, want %q", pair[0], pair[1], got, want)
		}
	}
	labelled := objectOf(reference.Get("labelled"))
	if got, want := LabelledLines("Note", jsString(labelled.Get("text")), "  "), stringList(labelled.Get("lines")); !reflect.DeepEqual(got, want) {
		t.Errorf("LabelledLines = %q, want %q", got, want)
	}
	quote := objectOf(reference.Get("quote"))
	quoted := stringList(quote.Get("quoted"))
	for index, argument := range stringList(quote.Get("args")) {
		if got := QuoteArgument(argument, true); got != quoted[index] {
			t.Errorf("QuoteArgument(%q) = %q, want %q", argument, got, quoted[index])
		}
	}
}

func TestTerminalSafe(t *testing.T) {
	cases := map[string]string{
		"plain":               "plain",
		"a\r\nb\r":            "a\r\nb\r",
		"a\rb":                "a\uFFFDb",
		"tab\tnew\nline":      "tab\tnew\nline",
		"\x1b[31mred":         "\uFFFD[31mred",
		"\u0085\u200f\u2067x": "\uFFFD\uFFFD\uFFFDx",
		"é and 日本":            "é and 日本",
		// A raw C1 byte in a POSIX file name is a control sequence to an 8-bit terminal; Node decodes it to U+FFFD.
		"\x9b31mred": "\uFFFD31mred",
	}
	for input, want := range cases {
		if got := TerminalSafe(input); got != want {
			t.Errorf("TerminalSafe(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestFormatImpact(t *testing.T) {
	impact := func(members ...jsv.Member) *jsv.Object { return jsv.NewObject(members...) }
	cases := []struct {
		impact jsv.Value
		want   string
	}{
		{jsv.Undefined, ""},
		{impact(jsv.Member{Key: "kind", Value: "estimated"}, jsv.Member{Key: "unit", Value: "ms"}), ""},
		{impact(
			jsv.Member{Key: "kind", Value: "measured"}, jsv.Member{Key: "before", Value: 12345.0},
			jsv.Member{Key: "after", Value: 1.0}, jsv.Member{Key: "unit", Value: "ms"}, jsv.Member{Key: "method", Value: "probe.."},
		), "Impact: 12 s measured -> 1 ms measured; method: probe.."},
	}
	for _, testCase := range cases {
		if got := FormatImpact(testCase.impact); got != testCase.want {
			t.Errorf("FormatImpact = %q, want %q", got, testCase.want)
		}
	}
}

func checkRunWith(code int, stdout string, count int, automatic bool) *ChildRun {
	return &ChildRun{Code: code, Stdout: stdout, FindingCount: &count, HasAutomaticFixes: automatic}
}

func TestCheckTextPreviewAndCoverage(t *testing.T) {
	selected := []Checker{{"perf", "Performance", "performance"}, {"maint", "Maintainability", "maintainability"}}
	bulk := "a.ts:1:1 [n-plus-one #0123456789ab] low: x\nFix all: npx loadwise perf -p . --fix --only 0123456789ab\n1 file(s) checked, 1 finding(s).\n"
	runs := []*ChildRun{checkRunWith(1, bulk, 1, true), checkRunWith(0, "", 0, false)}
	options := CheckOptions{ProjectPath: "apps/web", Selected: selected, Windows: true, CompleteFixCoverage: true, HasProjectConfig: true}

	stdout, _ := CheckText(options, runs, 1)
	for _, want := range []string{"\nPreview automatic fixes:\nnpx loadwise fix ./apps/web\n", "== Maintainability ==\n", "Nothing to check.\n", "\nTotal: 1 finding.\n"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("missing %q in\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "Fix all:") {
		t.Errorf("the checker's own Fix all line should be hidden:\n%s", stdout)
	}

	options.CompleteFixCoverage = false
	stdout, _ = CheckText(options, runs, 1)
	if !strings.Contains(stdout, "Resolve the incomplete scan") || !strings.Contains(stdout, "reported (scan incomplete).") {
		t.Errorf("incomplete coverage not reported:\n%s", stdout)
	}

	options.HasProjectConfig = false
	stdout, _ = CheckText(options, []*ChildRun{nil, runs[1]}, 0)
	if !strings.HasSuffix(stdout, "\n"+skippedCheckerNextStep+"\n") || !strings.HasPrefix(stdout, "Performance skipped (no tsconfig.json or jsconfig.json).\n\n== Maintainability ==\n") {
		t.Errorf("skipped checker not reported:\n%s", stdout)
	}

	failed := &ChildRun{Code: 2, Stderr: "boom\x1b\n"}
	stdout, stderr := CheckText(CheckOptions{ProjectPath: ".", Selected: selected[:1]}, []*ChildRun{failed}, 2)
	if !strings.Contains(stdout, "No result: the performance checker failed (exit code 2); see the notes below.\n") || stderr != "boom\uFFFD\n" {
		t.Errorf("failed checker: stdout %q stderr %q", stdout, stderr)
	}
}

func TestScanScopeAndPreviewCommand(t *testing.T) {
	since := "-main"
	config := "cfg\u200b.json"
	options := CheckOptions{
		ProjectPath: "C:/elsewhere",
		Selected:    []Checker{{Name: "perf"}, {Name: "sec"}},
		Values:      CheckValues{ChangedSince: &since, Workspace: []string{"api", "web"}, Config: &config},
		Windows:     true,
	}
	want := "Scope: C:/elsewhere (changed since -main) | Workspaces: api, web | Config: cfg\uFFFD.json\nCheckers: perf, sec\n\n"
	if got := ScanScope(options, ""); got != want {
		t.Errorf("ScanScope = %q, want %q", got, want)
	}
	if _, ok := PreviewCommand(options); ok {
		t.Error("an argument with a format character must not be previewed")
	}
	options.Values.Config = nil
	got, ok := PreviewCommand(options)
	if want := "npx loadwise fix C:/elsewhere --workspace api --workspace web '--changed-since=-main'"; !ok || got != want {
		t.Errorf("PreviewCommand = %q, %v; want %q", got, ok, want)
	}
}

func TestCombinedReport(t *testing.T) {
	parsed := jsv.NewObject(jsv.Member{Key: "findings", Value: []any{}})
	report := CombinedReport(CombinedInput{
		Format:   "json",
		Selected: []Checker{{"perf", "Performance", "performance"}, {"maint", "Maintainability", "maintainability"}, {"a11y", "Accessibility", "accessibility"}, {"sec", "Security", "security"}},
		Runs:     []*ChildRun{{Code: 0}, {Code: 3}, {NotApplicable: "no-frontend-sources"}, nil},
		Parsed:   []*jsv.Object{parsed, nil, nil, nil},
	})
	want := `{"performance":{"findings":[]},"maintainability":null,"accessibility":null,"security":null,` +
		`"_coverage":{"maintainability":{"status":"incomplete","exitCode":3},` +
		`"accessibility":{"status":"not-applicable","reason":"no-frontend-sources"},` +
		`"security":{"status":"incomplete","reason":"no-source-config"}}}`
	if got := jsv.MustStringify(report, 0); got != want {
		t.Errorf("CombinedReport = %s", got)
	}
}

// path.win32 keeps the server and share of a UNC path when the working directory is on another root.
func TestMaintLocationOutsideTheWorkingDirectoryRoot(t *testing.T) {
	report := jsv.NewObject(
		jsv.Member{Key: "mode", Value: "source"},
		jsv.Member{Key: "scannedFiles", Value: 1.0},
		jsv.Member{Key: "contractFindingCount", Value: 0.0},
		jsv.Member{Key: "findings", Value: []any{jsv.NewObject(
			jsv.Member{Key: "file", Value: "src/a.ts"}, jsv.Member{Key: "line", Value: 1.0}, jsv.Member{Key: "column", Value: 2.0},
			jsv.Member{Key: "ruleId", Value: "r"}, jsv.Member{Key: "id", Value: "abc"}, jsv.Member{Key: "message", Value: "m"},
			jsv.Member{Key: "impactLevel", Value: "low"})}},
	)
	for root, want := range map[string]string{
		`\\server\share\repo`: "//server/share/repo/src/a.ts:1:2 [r #abc] low: m\n",
		`D:\repo`:             "D:/repo/src/a.ts:1:2 [r #abc] low: m\n",
		`C:\WORK\app`:         "app/src/a.ts:1:2 [r #abc] low: m\n",
	} {
		got, _ := MaintOutput(report, MaintOptions{Format: "text", Root: root, Cwd: `C:\work`, Windows: true})
		if !strings.HasPrefix(got, want) {
			t.Errorf("root %s: %q, want prefix %q", root, got, want)
		}
	}
}

func TestQuoteArgumentQuotesNonASCIILetters(t *testing.T) {
	for argument, want := range map[string]string{"src": "src", "\u017Frc": "'\u017Frc'", "\u212A": "'\u212A'"} {
		if got := QuoteArgument(argument, false); got != want {
			t.Errorf("QuoteArgument(%q) = %q, want %q", argument, got, want)
		}
	}
}

func TestWithoutBulkFix(t *testing.T) {
	bulk := "Fix all: npx loadwise perf -p . --fix --only 0123456789ab,0123456789ab-2\n"
	for input, want := range map[string]string{
		"a\nb\n":                      "a\nb\n",
		bulk:                          "",
		"a\n" + bulk + "b\n" + bulk:   "a\nb\n",
		"quoted " + bulk + bulk + "c": "quoted " + bulk + "c",
	} {
		if got := withoutBulkFix(input); got != want {
			t.Errorf("withoutBulkFix(%q) = %q, want %q", input, got, want)
		}
	}
}
