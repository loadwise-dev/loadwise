package checkrun

// The cases of test/shared/reporting/baseline.test.ts, baseline-scope.test.ts, baseline-contexts.test.ts and
// baseline-lines.test.ts that no other test here holds. Already held elsewhere: sorted distinct contexts
// (baseline_contexts_test.go), exact tokens of a row (baseline_rows_test.go), an overlapping refresh
// (claim_test.go), unusable baseline paths (user_mistakes_test.go) and a skipped file's section (check_modes_test.go).

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

// applyBaseline is applyBaselineOptions: one pillar's findings written to or read against the project's baseline.
func applyBaseline(t *testing.T, project, flag string, scan baselineScan, findings ...*jsv.Object) finish.BaselineResult {
	t.Helper()
	environment := modeEnvironment(t.TempDir())
	check, err := lwconfig.ParseCheckArgs(strings.Fields(flag), project, environment)
	if err != nil {
		t.Fatal(err)
	}
	c := newScanContext(Options{Cwd: project, Getenv: environment}, environment).context
	c.check = check
	if scan.pillar == "" {
		scan.pillar = "performance"
	}
	scan.projectRoot = project
	if scan.absoluteFileOf == nil {
		scan.absoluteFileOf = func(file string) string {
			if filepath.IsAbs(file) {
				return file
			}
			return filepath.Join(project, file)
		}
	}
	return c.baselineFor(scan)(jsv.NewObject(), findings)
}

// found is a finding; an empty file or a zero line leaves the field out.
func found(rule, file string, line int, id string) *jsv.Object {
	finding := jsv.NewObject(jsv.Member{Key: "ruleId", Value: rule}, jsv.Member{Key: "message", Value: rule})
	if file != "" {
		finding.Set("file", file)
	}
	if line > 0 {
		finding.Set("line", float64(line))
	}
	finding.Set("id", id)
	return finding
}

func written(t *testing.T, result finish.BaselineResult) {
	t.Helper()
	if result.Err != nil || !result.Written {
		t.Fatalf("not written: %+v", result)
	}
}

func wantsRead(t *testing.T, result finish.BaselineResult, hidden, fresh, stale int) {
	t.Helper()
	if result.Err != nil || result.Note == nil {
		t.Fatalf("not read: %+v", result)
	}
	if result.Note.Hidden != hidden || len(result.Findings) != fresh || result.Note.Stale == nil || *result.Note.Stale != stale {
		t.Fatalf("hidden %d, new %d, stale %v; want %d, %d, %d", result.Note.Hidden, len(result.Findings), result.Note.Stale, hidden, fresh, stale)
	}
}

type recordedRow struct {
	RuleID, File, Fingerprint string
	Count                     int
}

func recordedRows(t *testing.T, project, pillar string) []recordedRow {
	t.Helper()
	var document struct {
		Pillars map[string]struct{ Findings []recordedRow }
	}
	if err := json.Unmarshal([]byte(baselineText(t, project)), &document); err != nil {
		t.Fatal(err)
	}
	return document.Pillars[pillar].Findings
}

func recordedFiles(t *testing.T, project, pillar string) []string {
	t.Helper()
	files := []string{}
	for _, row := range recordedRows(t, project, pillar) {
		files = append(files, row.File)
	}
	return slices.Compact(files)
}

func TestBaselineWritesRespectWhatTheScanCouldSee(t *testing.T) {
	declarative := []lwconfig.DeclarativeImportRule{{RuleID: "project-example--ban"}}
	project := writeProject(t, map[string]string{})
	maintainability := baselineScan{pillar: "maintainability", projectRules: declarative}
	written(t, applyBaseline(t, project, "--write-baseline", maintainability,
		found("project-example--ban", "ban.ts", 0, "ban"), found("project-example--missing", "missing.ts", 0, "missing")))
	maintainability.minImpact = "medium"
	written(t, applyBaseline(t, project, "--write-baseline", maintainability))
	if files := recordedFiles(t, project, "maintainability"); !slices.Equal(files, []string{"ban.ts", "missing.ts"}) {
		t.Errorf("above the threshold: %v", files)
	}
	maintainability.minImpact = "low"
	written(t, applyBaseline(t, project, "--write-baseline", maintainability))
	if files := recordedFiles(t, project, "maintainability"); !slices.Equal(files, []string{"missing.ts"}) {
		t.Errorf("at the threshold: %v", files)
	}

	project = writeProject(t, map[string]string{})
	written(t, applyBaseline(t, project, "--write-baseline", baselineScan{},
		found("rule", "src/a.ts", 0, "a"), found("rule", "lib/b.ts", 0, "b")))
	for _, step := range []struct {
		scanned string
		kept    []string
	}{{"src", []string{"lib/b.ts"}}, {".", []string{}}} {
		written(t, applyBaseline(t, project, "--write-baseline", baselineScan{scannedPaths: []string{filepath.Join(project, step.scanned)}}))
		if files := recordedFiles(t, project, "performance"); !slices.Equal(files, step.kept) {
			t.Errorf("scan of %s kept %v", step.scanned, files)
		}
	}
}

func TestPartialWritesRetainMovedRules(t *testing.T) {
	const moved = `{"ruleId":"swallowed-error","file":"other.ts","fingerprint":"existing","count":2}`
	for _, oldFirst := range []bool{false, true} {
		for _, reliability := range []string{"", `,"reliability":{"findings":[]}`} {
			project := writeProject(t, map[string]string{
				defaultBaselineFileName: `{"version":1,"pillars":{"performance":{"findings":[` + moved + `]}` + reliability + `}}`,
			})
			write := func(pillar, scanned string) {
				written(t, applyBaseline(t, project, "--write-baseline",
					baselineScan{pillar: pillar, scannedPaths: []string{filepath.Join(project, scanned)}}))
			}
			counts := func(performance, reliability int) {
				if got := len(recordedRows(t, project, "performance")); got != performance {
					t.Errorf("performance keeps %d, want %d", got, performance)
				}
				if got := len(recordedRows(t, project, "reliability")); got != reliability {
					t.Errorf("reliability keeps %d, want %d", got, reliability)
				}
			}
			if oldFirst {
				write("performance", ".")
			}
			write("reliability", "src")
			counts(0, 1)
			write("reliability", ".")
			counts(0, 0)
		}
	}
}

func TestFileLessFindingsDoNotDependOnTheFolder(t *testing.T) {
	project := writeProject(t, map[string]string{"nested/example.ts": ""})
	table := found("example", "", 0, "table")
	written(t, applyBaseline(t, project, "--write-baseline", baselineScan{}, table))
	elsewhere := func(file string) string { return filepath.Join(project, "nested", file) }
	wantsRead(t, applyBaseline(t, project, "--baseline", baselineScan{absoluteFileOf: elsewhere}, table), 1, 0, 0)
	written(t, applyBaseline(t, project, "--write-baseline", baselineScan{absoluteFileOf: elsewhere}, table))
	if files := recordedFiles(t, project, "performance"); !slices.Equal(files, []string{""}) {
		t.Errorf("recorded %v", files)
	}
}

func TestBaselineCountsCopies(t *testing.T) {
	project := writeProject(t, map[string]string{"a.ts": "a()\n", "b.ts": "b()\n"})
	a := func(id string) *jsv.Object { return found("rule", "a.ts", 1, id) }
	b := found("rule", "b.ts", 1, "bbb")
	written(t, applyBaseline(t, project, "--write-baseline", baselineScan{}, a("aaa"), a("aaa-2"), b))
	rows := recordedRows(t, project, "performance")
	if len(rows) != 2 || rows[0].Count != 2 || rows[1].Count != 1 || len(rows[0].Fingerprint) != 12 {
		t.Fatalf("rows %+v", rows)
	}
	grown := applyBaseline(t, project, "--baseline", baselineScan{}, a("aaa"), a("aaa-2"), a("aaa-3"), b)
	wantsRead(t, grown, 3, 1, 0)
	if grown.Findings[0].Str("id") != "aaa-3" {
		t.Errorf("reported %s", grown.Findings[0].Str("id"))
	}
	wantsRead(t, applyBaseline(t, project, "--baseline", baselineScan{}, a("aaa")), 1, 0, 2)
	// A changed source line is no longer the recorded one.
	writeSource(t, project, "b.ts", "c()\n")
	wantsRead(t, applyBaseline(t, project, "--baseline", baselineScan{}, a("aaa"), a("aaa-2"), b), 2, 1, 1)
}

func TestBaselineFileShape(t *testing.T) {
	project := writeProject(t, map[string]string{"a.ts": "a()\n", "Api.ts": "call()\n", "api-client.ts": "call()\n", "ä.ts": "call()\n"})
	nested := "--write-baseline reports/nested/baseline.json"
	t.Chdir(project)
	written(t, applyBaseline(t, project, nested, baselineScan{}))
	if _, err := os.Stat(filepath.Join(project, "reports", "nested", "baseline.json")); err != nil {
		t.Error(err)
	}
	written(t, applyBaseline(t, project, "--write-baseline", baselineScan{},
		found("rule", "ä.ts", 1, "id0"), found("rule", "api-client.ts", 1, "id1"), found("rule", "Api.ts", 1, "id2")))
	if files := recordedFiles(t, project, "performance"); !slices.Equal(files, []string{"Api.ts", "api-client.ts", "ä.ts"}) {
		t.Errorf("order %v", files)
	}
	for _, section := range []string{`{"findings":{}}`, `{"findings":[null]}`, `{"findings":[{"ruleId":"rule","count":1}]}`} {
		writeSource(t, project, defaultBaselineFileName, `{"version":1,"pillars":{"performance":`+section+`}}`)
		for _, flag := range []string{"--baseline", "--write-baseline"} {
			result := applyBaseline(t, project, flag, baselineScan{}, found("rule", "a.ts", 1, "aaa"))
			want := `Baseline must be { "version": 1, "pillars": { ... } }: ` + filepath.Join(project, defaultBaselineFileName) + recreateBaseline
			if result.Err == nil || result.Err.Error() != want {
				t.Errorf("%s %s: %v", flag, section, result.Err)
			}
		}
	}
}

func TestOlderFingerprintsAreStillRead(t *testing.T) {
	const call = "return await fetch(u);"
	project := writeProject(t, map[string]string{
		"a.ts":     "function a(u) {\n" + call + "\n}\nfunction b(u) {\n" + call + "\n}",
		"src/a.ts": "call()\n",
	})
	entry := func(file, fingerprint string, count int) string {
		return fmt.Sprintf(`{"version":1,"pillars":{"performance":{"findings":[{"ruleId":"rule","file":%q,"fingerprint":%q,"count":%d}]}}}`,
			file, fingerprint, count)
	}
	// The raw text of the line, before declarations told identical lines apart.
	writeSource(t, project, defaultBaselineFileName, entry("a.ts", finish.HashParts("rule", "a.ts", call), 2))
	wantsRead(t, applyBaseline(t, project, "--baseline", baselineScan{idRoot: project},
		found("rule", "a.ts", 2, "one"), found("rule", "a.ts", 5, "two")), 2, 0, 0)
	// Keyed against the scanned folder rather than the baseline's.
	writeSource(t, project, defaultBaselineFileName, entry("src/a.ts", finish.HashParts("rule", "a.ts", "call()"), 1))
	wantsRead(t, applyBaseline(t, project, "--baseline", baselineScan{idRoot: filepath.Join(project, "src")},
		found("rule", "src/a.ts", 1, "one")), 1, 0, 0)
}

func TestBaselineToleratesFormattingOnly(t *testing.T) {
	project := writeProject(t, map[string]string{"a.ts": "consume(  'keep  these spaces'  );\nconsumeRegex( /a  b/ );\n" +
		"consumeText( 'a  b' );\nconsumeTemplate( `a  b` );"})
	rows := []*jsv.Object{found("rule", "a.ts", 1, "1"), found("rule", "a.ts", 2, "2"), found("rule", "a.ts", 3, "3"), found("rule", "a.ts", 4, "4")}
	written(t, applyBaseline(t, project, "--write-baseline", baselineScan{}, rows...))
	writeSource(t, project, "a.ts", "consume('keep  these spaces')\nconsumeRegex(/a b/)\nconsumeText('a b')\nconsumeTemplate(`a b`)")
	result := applyBaseline(t, project, "--baseline", baselineScan{}, rows...)
	wantsRead(t, result, 1, 3, 3)

	// A semicolon that kept two statements apart is not formatting.
	project = writeProject(t, map[string]string{"a.ts": "consume('x');\n[1].forEach(report)\n"})
	first := found("rule", "a.ts", 1, "1")
	written(t, applyBaseline(t, project, "--write-baseline", baselineScan{}, first))
	writeSource(t, project, "a.ts", "consume('x')\n[1].forEach(report)\n")
	wantsRead(t, applyBaseline(t, project, "--baseline", baselineScan{}, first), 0, 1, 1)
}

func TestFileLevelFindingsAreToldApartByTheirIDs(t *testing.T) {
	project := writeProject(t, map[string]string{"a.ts": "export {};\n"})
	scan := baselineScan{idRoot: project}
	written(t, applyBaseline(t, project, "--write-baseline", scan, found("rule", "a.ts", 0, "first-id")))
	wantsRead(t, applyBaseline(t, project, "--baseline", scan, found("rule", "a.ts", 0, "first-id")), 1, 0, 0)
	wantsRead(t, applyBaseline(t, project, "--baseline", scan, found("rule", "a.ts", 0, "new-id")), 0, 1, 1)
}

func TestManyRowsAreNormalizedInAnyOrder(t *testing.T) {
	var text strings.Builder
	for index := range 128 {
		fmt.Fprintf(&text, "record( %d );\n", index)
	}
	file := filepath.ToSlash(filepath.Join(writeProject(t, map[string]string{"many.ts": text.String()}), "many.ts"))
	var findings []*jsv.Object
	for line := 128; line > 0; line-- {
		findings = append(findings, found("rule", file, line, "id"))
	}
	lookup := (&Context{}).normalizedBaselineLines(findings)
	for line := 1; line <= 128; line++ {
		want := baselineTokensPrefix + fmt.Sprintf(`[true,["record","(","%d",")"]]`, line-1)
		if got, ok := lookup(file, float64(line)); !ok || got != want {
			t.Fatalf("line %d: %q", line, got)
		}
	}
}

func complexSource(name string) string {
	text := "export function " + name + "(value) {\n"
	for index := range 16 {
		text += fmt.Sprintf("if (value === %d) console.log(%d);\n", index, index)
	}
	return text + "}\n"
}

type maintReport struct {
	Maintainability struct {
		BaselineHidden int
		BaselineStale  *int
		Findings       []struct{ RuleID, File string }
	}
}

func maintAgainstBaseline(t *testing.T, project string, args ...string) maintReport {
	t.Helper()
	result := runMode(t, project, append([]string{"--only", "maint", "--json", "--fail-on", "all", "--baseline"}, args...))
	var report maintReport
	if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
		t.Fatalf("%v: %s %s", err, result.Stdout, result.Stderr)
	}
	return report
}

func wantsMaint(t *testing.T, step string, report maintReport, hidden int, stale *int, newRules int) {
	t.Helper()
	got := report.Maintainability
	sameStale := stale == nil && got.BaselineStale == nil || stale != nil && got.BaselineStale != nil && *stale == *got.BaselineStale
	complex := 0
	for _, finding := range got.Findings {
		if finding.RuleID == "high-branch-complexity" {
			complex++
		}
	}
	if got.BaselineHidden != hidden || !sameStale || complex != newRules {
		t.Errorf("%s: %+v stale %v", step, got, got.BaselineStale)
	}
}

func TestMaintBaselineThroughTheCheck(t *testing.T) {
	none, one := 0, 1
	project := writeProject(t, map[string]string{"a.ts": complexSource("dispatch")})
	missing := runMode(t, project, []string{"--only", "maint", "--baseline"})
	wantsOutput(t, missing, 2, "Baseline not found")
	wantsOutput(t, runMode(t, project, []string{"--only", "maint", "--baseline", "a.ts/accepted.json"}), 2, "Baseline not found")
	wantsOutput(t, runMode(t, project, []string{"--only", "maint", "--write-baseline"}), 0, "Wrote 1 finding(s) to loadwise-baseline.json.")
	wantsMaint(t, "unchanged", maintAgainstBaseline(t, project), 1, &none, 0)
	writeSource(t, project, "a.ts", strings.Repeat("// spacer\n", 10)+complexSource("dispatch"))
	wantsMaint(t, "moved down", maintAgainstBaseline(t, project), 1, &none, 0)
	writeSource(t, project, "a.ts", complexSource("dispatch")+complexSource("dispatch"))
	wantsMaint(t, "one copy more", maintAgainstBaseline(t, project), 1, &none, 1)
	writeSource(t, project, "a.ts", complexSource("renamed"))
	wantsMaint(t, "changed line", maintAgainstBaseline(t, project), 0, &one, 1)
	writeSource(t, project, "a.ts", "export const fine = 1;\n")
	wantsMaint(t, "fixed", maintAgainstBaseline(t, project), 0, &one, 0)
	wantsOutput(t, runMode(t, project, []string{"--only", "maint", "--baseline"}), 0, "1 stale baseline entries")
	if len(recordedRows(t, project, "maintainability")) != 1 {
		t.Error("reading changed the baseline")
	}
}

func TestBaselineAcrossFolders(t *testing.T) {
	project := writeProject(t, map[string]string{"src/a.ts": complexSource("dispatch"), "lib/b.ts": complexSource("route")})
	if result := runMode(t, project, []string{"--only", "maint", "--write-baseline"}); result.Code != 0 {
		t.Fatal(result.Stderr)
	}
	both := []string{"lib/b.ts", "src/a.ts"}
	result := runMode(t, project, []string{"src", "--only", "maint", "--write-baseline", "loadwise-baseline.json"})
	if files := recordedFiles(t, project, "maintainability"); result.Code != 0 || !slices.Equal(files, both) {
		t.Fatalf("a subfolder write kept %v: %s", files, result.Stderr)
	}
	// A partial scan cannot tell which recorded findings are gone.
	wantsMaint(t, "subfolder", maintAgainstBaseline(t, project, "loadwise-baseline.json", "src"), 1, nil, 0)
	wantsMaint(t, "from the subfolder", maintAgainstBaseline(t, filepath.Join(project, "src"), "../loadwise-baseline.json"), 1, nil, 0)
}

func TestChangedLineScansLeaveStaleUnknown(t *testing.T) {
	project := writeProject(t, map[string]string{"a.ts": complexSource("dispatch"), "tsconfig.json": pruneTsconfig})
	gitIn(t, project, "init", "-q")
	gitIn(t, project, "add", "-A")
	gitIn(t, project, "commit", "-q", "-m", "base")
	if result := runMode(t, project, []string{"--only", "maint", "--write-baseline"}); result.Code != 0 {
		t.Fatal(result.Stderr)
	}
	writeSource(t, project, "a.ts", complexSource("dispatch")+"\n// A change outside the recorded findings.\n")
	gitIn(t, project, "add", "a.ts")
	for _, scope := range [][]string{{"--staged"}, {"--changed-since", "HEAD"}, {"--uncommitted"}} {
		wantsMaint(t, strings.Join(scope, " "), maintAgainstBaseline(t, project, scope...), 0, nil, 0)
	}
}
