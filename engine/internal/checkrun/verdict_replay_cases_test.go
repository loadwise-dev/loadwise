package checkrun

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

const loadSource = "export function load(ids: string[]) {\n  const rows = fetchAll(ids, { limit: 10 });\n  return rows;\n}\n"

const rewrappedLoadSource = "export function load(ids: string[]) {\n  const rows = fetchAll(\n    ids,\n    { limit: 10 },\n  );\n  return rows;\n}\n"

// verdictProject is a project whose review history lives in a state folder of its own.
type verdictProject struct {
	t                      *testing.T
	root, stateBase, store string
}

func newVerdictProject(t *testing.T) verdictProject {
	t.Helper()
	project := verdictProject{t: t, root: t.TempDir(), stateBase: t.TempDir()}
	project.write("package.json", "{}")
	realRoot, _ := realpath(project.root)
	project.store = makeHistoryStore(t, project.stateBase, realRoot, "")
	return project
}

func (p verdictProject) write(name, content string) {
	p.t.Helper()
	target := filepath.Join(p.root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

func (p verdictProject) context(name string, line, column int) string {
	return contextHashOf(filepath.Join(p.root, filepath.FromSlash(name)), line, column, column > 0)
}

func (p verdictProject) review(outcomes ...reviewOutcome) {
	p.t.Helper()
	writeReviewFile(p.t, p.store, "1700000000001-00000000000000000001-00000000-0000-0000-0000-000000000001.review.json", outcomes)
}

// reasons is what a fresh run gives each finding, through the finisher as a scan does.
func (p verdictProject) reasons(findings ...*jsv.Object) []string {
	p.t.Helper()
	env := StandaloneEnv(p.root)
	env.Remembered = newVerdictGuard(testStateEnv(p.stateBase), testFlavor()).remembered
	var copies []*jsv.Object
	for _, finding := range findings {
		copied := jsv.NewObject()
		for _, key := range []string{"id", "ruleId", "file", "line", "column", "contextualReason"} {
			if finding.Has(key) {
				copied.Set(key, finding.Get(key))
			}
		}
		copies = append(copies, copied)
	}
	var reasons []string
	for _, finding := range finish.NewSettings(env, finish.SettingsInput{}).Apply(copies, p.root) {
		reasons = append(reasons, finding.Str("contextualReason"))
	}
	return reasons
}

func (p verdictProject) hidden(findings ...*jsv.Object) []bool {
	p.t.Helper()
	var hidden []bool
	for _, reason := range p.reasons(findings...) {
		hidden = append(hidden, strings.HasPrefix(reason, verdictReasonPrefix))
	}
	return hidden
}

func site(ruleID, id string, line, column int) *jsv.Object {
	finding := findingObj(ruleID, "src/app.ts", float64(line))
	finding.Set("id", id)
	if column > 0 {
		finding.Set("column", float64(column))
	}
	return finding
}

func reviewed(ruleID, sourceLine, status, evidence string) reviewOutcome {
	return reviewOutcome{ID: "reviewed", RuleID: ruleID, RootFile: "src/app.ts", LineHash: hashVerdictLine(sourceLine),
		Status: status, Evidence: evidence}
}

const repeatedFind = "array-repeated-find"

func TestTheContextFingerprintSurvivesRewrappingButNotAChangedStatementOrDeclaration(t *testing.T) {
	project := newVerdictProject(t)
	contextOf := func(source string) string {
		project.write("src/app.ts", source)
		return project.context("src/app.ts", 2, 0)
	}
	before := contextOf(loadSource)
	if before == "" || contextOf(rewrappedLoadSource) != before {
		t.Error("rewrapping changed the fingerprint")
	}
	if contextOf(strings.Replace(rewrappedLoadSource, "{ limit: 10 }", "{ limit: 20 }", 1)) == before {
		t.Error("another statement kept the fingerprint")
	}
	if contextOf(strings.Replace(loadSource, "function load", "function loadAll", 1)) == before {
		t.Error("another declaration kept the fingerprint")
	}
	if project.context("src/missing.ts", 1, 0) != "" {
		t.Error("a missing file has a fingerprint")
	}
}

func TestTheContextFingerprintKeepsTheDiagnosticBlockAndOperandSeparatingCommas(t *testing.T) {
	project := newVerdictProject(t)
	contextOf := func(source string, column int) string {
		project.write("src/app.ts", source)
		return project.context("src/app.ts", 1, column)
	}
	const first, second = "function handle(req) { return JSON.parse(req.body.first) }\n", "function handle(req) { return JSON.parse(req.body.second) }\n"
	column := len("function handle(req) { return ") + 1
	if contextOf(first, column) == contextOf(second, column) {
		t.Error("the block holding the diagnostic is left out")
	}
	// Without a column the body stays elided.
	if contextOf(first, 0) != contextOf(second, 0) {
		t.Error("the body is part of the fingerprint without a column")
	}
	separated := contextOf("const pair = [a, +b];\n", 0)
	if contextOf("const pair = [a + b];\n", 0) == separated {
		t.Error("a comma between operands is dropped")
	}
	if contextOf("const pair = [\n  a,\n  +b,\n];\n", 0) != separated {
		t.Error("a trailing comma changed the fingerprint")
	}
	project.write("src/app.ts", "function load() {\n  return [\n    rows.find(left),\n    rows.find(right)\n  ];\n}")
	if left := project.context("src/app.ts", 3, 5); left == "" || project.context("src/app.ts", 4, 5) != left {
		t.Error("two calls of one statement have different fingerprints")
	}
}

func TestAVerdictSurvivesARewrapThroughItsContextButNotASemanticEdit(t *testing.T) {
	project := newVerdictProject(t)
	project.write("src/app.ts", loadSource)
	context := project.context("src/app.ts", 2, 0)
	outcome := reviewed(repeatedFind, "  const rows = fetchAll(ids, { limit: 10 });", "false-positive", "because")
	finding := site(repeatedFind, "f", 2, 0)
	project.review(outcome)
	// A verdict saved without a context hash keeps matching by its line hash only.
	if !project.hidden(finding)[0] {
		t.Fatal("the reviewed line is shown")
	}
	project.write("src/app.ts", rewrappedLoadSource)
	if project.hidden(finding)[0] {
		t.Error("a verdict without a context hash survived a rewrap")
	}
	outcome.ContextHash = &context
	project.review(outcome)
	if !project.hidden(finding)[0] {
		t.Error("the rewrap lost the verdict")
	}
	project.write("src/app.ts", strings.Replace(rewrappedLoadSource, "{ limit: 10 }", "{ limit: 20 }", 1))
	if project.hidden(finding)[0] {
		t.Error("a semantic edit kept the verdict")
	}
}

func TestOneVerdictHidesOneFindingThroughItsContextNotItsTwin(t *testing.T) {
	project := newVerdictProject(t)
	project.write("src/app.ts", loadSource)
	context := project.context("src/app.ts", 2, 0)
	outcome := reviewed(repeatedFind, "  const rows = fetchAll(ids, { limit: 10 });", "false-positive", "because")
	outcome.ContextHash = &context
	project.review(outcome)
	project.write("src/app.ts", rewrappedLoadSource+rewrappedLoadSource)
	if got := project.hidden(site(repeatedFind, "a", 2, 0), site(repeatedFind, "b", 10, 0)); !slices.Equal(got, []bool{true, false}) {
		t.Errorf("hidden %v", got)
	}
}

func TestAVerdictForOneOfTwoIdenticalLinesHidesOnlyThatLineInEitherOrder(t *testing.T) {
	project := newVerdictProject(t)
	project.write("src/app.ts", "export function trusted(res: Response) {\n  const target = config.home;\n  res.redirect(target);\n}\n"+
		"export function untrusted(res: Response, req: Request) {\n  const target = req.query.next;\n  res.redirect(target);\n}\n")
	context := project.context("src/app.ts", 3, 0)
	line := 3
	outcome := reviewed("open-redirect", "  res.redirect(target);", "intentional", "because")
	outcome.Line, outcome.ContextHash = &line, &context
	project.review(outcome)
	trusted, untrusted := site("open-redirect", "a", 3, 0), site("open-redirect", "b", 7, 0)
	if got := project.hidden(untrusted, trusted); !slices.Equal(got, []bool{false, true}) {
		t.Errorf("untrusted first: %v", got)
	}
	if got := project.hidden(trusted, untrusted); !slices.Equal(got, []bool{true, false}) {
		t.Errorf("trusted first: %v", got)
	}
}

func TestRemovingTheReviewedDeclarationDoesNotMoveItsVerdictToTheSurvivingCopy(t *testing.T) {
	declaration := func(name string) string { return "function " + name + "() {\n  return rows.find(match);\n}\n" }
	project := newVerdictProject(t)
	project.write("src/app.ts", declaration("left")+declaration("right"))
	context := project.context("src/app.ts", 2, 10)
	column := 10
	outcome := reviewed(repeatedFind, "  return rows.find(match);", "intentional", "because")
	outcome.ID, outcome.Column, outcome.ContextHash = "left", &column, &context
	project.review(outcome)
	project.write("src/app.ts", declaration("right"))
	if project.hidden(site(repeatedFind, "right", 2, column))[0] {
		t.Error("the verdict moved to another declaration")
	}
}

func TestAnAnalyzerReasonOutranksARememberedVerdict(t *testing.T) {
	project := newVerdictProject(t)
	project.write("src/app.ts", "const match = rows.find((row) => row.id === id);\n")
	project.review(reviewed(repeatedFind, "const match = rows.find((row) => row.id === id);", "false-positive", "fine"))
	finding := site(repeatedFind, "f", 1, 0)
	finding.Set("contextualReason", "Analyzer reason")
	if got := project.reasons(finding); got[0] != "Analyzer reason" {
		t.Errorf("got %q", got[0])
	}
}

func TestARememberedVerdictHoldsAFindingBackAcrossCheckersUntilItsLineChanges(t *testing.T) {
	lines := []string{"const rows = loadRows();", "const match = rows.find((row) => row.id === id);", "await fetch(url);",
		"res.redirect(req.query.next);", "export {};"}
	project := newVerdictProject(t)
	project.write("src/app.ts", strings.Join(lines, "\n"))
	outcome := func(ruleID string, line int, status string) reviewOutcome {
		saved := reviewed(ruleID, lines[line-1], status, ruleID+" is fine")
		saved.ID = ruleID
		return saved
	}
	project.review(outcome(repeatedFind, 2, "false-positive"), outcome("http-call-without-timeout", 3, "intentional"),
		outcome("open-redirect", 4, "false-positive"), outcome("json-parse-unguarded", 1, "verified"))
	at := func(ruleID string, line int) *jsv.Object { return site(ruleID, ruleID, line, 0) }
	got := project.reasons(at(repeatedFind, 2), at("http-call-without-timeout", 3), at("open-redirect", 4), at("json-parse-unguarded", 1))
	unproven := finish.DefaultHidingReason(at("json-parse-unguarded", 1))
	want := []string{verdictReasonPrefix + repeatedFind + " is fine", verdictReasonPrefix + "http-call-without-timeout is fine",
		verdictReasonPrefix + "open-redirect is fine", unproven}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
	// Moving or reindenting the line keeps the verdict; editing its text brings the finding back.
	project.write("src/app.ts", strings.Join([]string{lines[0], "// a new comment line", "   " + lines[1],
		"await fetch(url, { signal });", lines[3], lines[4]}, "\n"))
	got = project.reasons(at(repeatedFind, 3), at("http-call-without-timeout", 4), at("open-redirect", 5))
	want = []string{verdictReasonPrefix + repeatedFind + " is fine", finish.DefaultHidingReason(at("http-call-without-timeout", 4)),
		verdictReasonPrefix + "open-redirect is fine"}
	if !slices.Equal(got, want) {
		t.Errorf("moved: %q", got)
	}
}

func TestASameLineVerdictFollowsTheReviewedCallNotAnotherID(t *testing.T) {
	const source = "const pair = [rows.find(left), rows.find(right)];"
	project := newVerdictProject(t)
	project.write("src/app.ts", source)
	column := strings.LastIndex(source, "rows.find") + 1
	outcome := reviewed(repeatedFind, source, "false-positive", "second call")
	outcome.ID, outcome.Column = "fc30fc18aea7-2", &column
	project.review(outcome)
	if got := project.reasons(site(repeatedFind, "another-root", 1, column)); got[0] != verdictReasonPrefix+"second call" {
		t.Errorf("got %q", got[0])
	}
}

func TestSplitCallsOfAStatementDoNotTakeAnUncertainVerdict(t *testing.T) {
	const pair = "  return [rows.find(left), rows.find(right)];"
	const split = "  return [\n    rows.find(left),\n    rows.find(right)\n  ];"
	const joined = "  return [\n    rows.find(left), rows.find(right)\n  ];"
	project := newVerdictProject(t)
	write := func(body string) { project.write("src/app.ts", "function load() {\n"+body+"\n}") }
	save := func(id string, line, column int) {
		outcome := reviewed(repeatedFind, strings.Split("function load() {\n"+pair+"\n}", "\n")[1], "intentional", "one")
		context := project.context("src/app.ts", line, column)
		outcome.ID, outcome.Column, outcome.ContextHash = id, &column, &context
		project.review(outcome)
	}
	left, right := site(repeatedFind, "e6cba8a94d09", 3, 5), site(repeatedFind, "cbbf5253faf2", 4, 5)
	// The first call of the joined line was reviewed; either call of the split statement could be it.
	write(pair)
	save("fc30fc18aea7", 2, strings.Index(pair, "rows.find")+1)
	write(split)
	for _, order := range [][]*jsv.Object{{left, right}, {right, left}} {
		if got := project.hidden(order...); !slices.Equal(got, []bool{false, false}) {
			t.Errorf("an ambiguous split call was hidden: %v", got)
		}
	}
	// An unsuffixed id on the second line cannot safely transfer to the first call when those lines are joined.
	outcome := reviewed(repeatedFind, "    rows.find(right)", "intentional", "right")
	column, context := 5, project.context("src/app.ts", 4, 5)
	outcome.ID, outcome.Column, outcome.ContextHash = "cbbf5253faf2", &column, &context
	project.review(outcome)
	write(joined)
	first, second := site(repeatedFind, "48a372c0e32a", 3, 5), site(repeatedFind, "48a372c0e32a-2", 3, 22)
	for _, order := range [][]*jsv.Object{{first, second}, {second, first}} {
		if got := project.hidden(order...); !slices.Equal(got, []bool{false, false}) {
			t.Errorf("a joined call was hidden: %v", got)
		}
	}
}
