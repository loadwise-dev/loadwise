package fix

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
)

// checkerCase is one `<checker> --fix` run over findings, without the scan before it.
type checkerCase struct {
	checker string
	// options are those of the scan's answer, as JSON members.
	options string
	answers string
	// terminal says whether questions can be asked.
	terminal bool
	confirm  func([]*jsv.Object) error
	// agent makes it the run of a coding agent, whose review history is kept.
	agent bool
}

func (sample checkerCase) run(t *testing.T, root string, findings ...*jsv.Object) (code int, stdout string, err error) {
	t.Helper()
	// Neither the user's review history nor the agent session these tests may run in takes part.
	for _, name := range []string{"LOCALAPPDATA", "XDG_STATE_HOME"} {
		t.Setenv(name, t.TempDir())
	}
	agent := "0"
	if sample.agent {
		agent = "1"
	}
	t.Setenv("LOADWISE_AGENT", agent)
	items := make([]any, len(findings))
	for index, finding := range findings {
		items[index] = finding
	}
	var output, notes bytes.Buffer
	session := &Session{Cwd: root, Stdout: &output, Stderr: &notes, Stdin: strings.NewReader(sample.answers), StdinTTY: sample.terminal, Confirm: sample.confirm}
	run, err := session.newCheckerFix(sample.checker, fmt.Sprintf(`{"fixScan":{"options":{%s},"project":%s,"directory":%[2]s,"incomplete":"","movedIds":[],"findings":%s}}`,
		sample.options, jsv.MustStringify(root, 0), jsv.MustStringify(items, 0)))
	if err != nil {
		t.Fatal(err)
	}
	code, err = run.apply()
	if notes.Len() > 0 {
		t.Log("stderr:", notes.String())
	}
	return code, output.String(), err
}

const unformatted = `"no-format":true`

func named(ids string) string {
	return `"json":true,"no-format":true,"only":["` + strings.ReplaceAll(ids, ",", `","`) + `"]`
}

func outcomes(t *testing.T, stdout string) string {
	t.Helper()
	parsed, err := jsv.Parse(stdout)
	report, _ := parsed.(*jsv.Object)
	if err != nil || report == nil {
		t.Fatalf("report %q: %v", stdout, err)
	}
	var groups []string
	for _, group := range []string{"applied", "alreadyApplied", "failed"} {
		items, _ := report.Array(group)
		var names []string
		for _, item := range items {
			if object, ok := item.(*jsv.Object); ok {
				item = object.Str("id")
			}
			names = append(names, item.(string))
		}
		groups = append(groups, group+" "+strings.Join(names, ","))
	}
	return strings.Join(groups, "; ")
}

func inFiles(file string, findings ...*jsv.Object) []*jsv.Object {
	for index, finding := range findings {
		finding.Set("file", file)
		finding.Set("line", float64(index+1))
		finding.Set("column", 1.0)
		finding.Set("message", "message of "+finding.Str("id"))
	}
	return findings
}

func TestCheckerFixNamed(t *testing.T) {
	const source = "one();\ntwo();\nthree();\n"
	first, second := replace("a.ts", 1, "one();", "begin();"), replace("a.ts", 3, "three();", "end();")
	for name, sample := range map[string]struct {
		findings             []*jsv.Object
		named, outcome, text string
		code                 int
	}{
		"two findings share a rewrite": {
			[]*jsv.Object{fixOf("a", first, second), fixOf("b", first, second)}, "a,b",
			"applied a; alreadyApplied b; failed ", "begin();\ntwo();\nend();\n", 0},
		"a shared part does not hide a conflict": {
			[]*jsv.Object{fixOf("a", first, second), fixOf("b", first, replace("a.ts", 3, "three();", "other();"))}, "a,b",
			"applied a; alreadyApplied ; failed b", "begin();\ntwo();\nend();\n", 2},
		"a later fix follows the lines an earlier one added": {
			[]*jsv.Object{fixOf("a", replace("a.ts", 1, "one();", "zero();\none();")), fixOf("b", second)}, "a,b",
			"applied a,b; alreadyApplied ; failed ", "zero();\none();\ntwo();\nend();\n", 0},
		"a fix that breaks the syntax is refused alone": {
			[]*jsv.Object{fixOf("a", replace("a.ts", 1, "one();", "one(;")), fixOf("b", second)}, "a,b",
			"applied b; alreadyApplied ; failed a", "one();\ntwo();\nend();\n", 2},
		"a file outside the project is refused alone": {
			[]*jsv.Object{fixOf("a", replace("../outside.ts", 1, "one();", "two();")), fixOf("b", second)}, "a,b",
			"applied b; alreadyApplied ; failed a", "one();\ntwo();\nend();\n", 2},
		"unknown and manual ids": {
			[]*jsv.Object{jsv.NewObject(jsv.Member{Key: "id", Value: "a"}, jsv.Member{Key: "ruleId", Value: "rule"}), fixOf("b", second)}, "x,a,b",
			"applied b; alreadyApplied ; failed x,a", "one();\ntwo();\nend();\n", 2},
		"a review-marked fix is applied when it is named": {
			[]*jsv.Object{marked(fixOf("a", first), reviewMark), marked(fixOf("b", second), reviewMark)}, "a",
			"applied a; alreadyApplied ; failed ", "begin();\ntwo();\nthree();\n", 0},
		"code that changed since the scan": {
			[]*jsv.Object{fixOf("a", replace("a.ts", 1, "gone();", "begin();"))}, "a",
			"applied ; alreadyApplied ; failed a", source, 2},
	} {
		for _, checker := range []string{"perf", maintCommand} {
			t.Run(checker+" "+name, func(t *testing.T) {
				root := project(t, map[string]string{"package.json": "{}", "a.ts": source})
				code, stdout, err := checkerCase{checker: checker, options: named(sample.named)}.run(t, root, inFiles("a.ts", sample.findings...)...)
				if err != nil || code != sample.code || outcomes(t, stdout) != sample.outcome {
					t.Errorf("exit %d, %s, %v\n%s", code, outcomes(t, stdout), err, stdout)
				}
				if text := textOf(t, root, "a.ts"); text != sample.text {
					t.Errorf("a.ts %q", text)
				}
			})
		}
	}
}

func TestMaintSharedChangesAcrossFiles(t *testing.T) {
	first := replace("a.ts", 1, "one();", "begin();")
	second := replace("b.ts", 1, "two();", "end();")
	for name, sample := range map[string]struct {
		initial []edit.Change
		shared  []edit.Change
		outcome string
		code    int
		wantB   string
	}{
		"shared first": {[]edit.Change{first}, []edit.Change{first, second}, "applied a; alreadyApplied ; failed b", 2, "two();\n"},
		"shared last":  {[]edit.Change{first}, []edit.Change{second, first}, "applied a; alreadyApplied ; failed b", 2, "two();\n"},
		"both shared":  {[]edit.Change{first, second}, []edit.Change{second, first}, "applied a; alreadyApplied b; failed ", 0, "end();\n"},
	} {
		t.Run(name, func(t *testing.T) {
			root := project(t, map[string]string{"a.ts": "one();\n", "b.ts": "two();\n"})
			findings := inFiles("a.ts", fixOf("a", sample.initial...), fixOf("b", sample.shared...))
			code, stdout, err := checkerCase{checker: maintCommand, options: named("a,b")}.run(t, root, findings...)
			if err != nil || code != sample.code || outcomes(t, stdout) != sample.outcome {
				t.Errorf("exit %d, %v\n%s", code, err, stdout)
			}
			if textOf(t, root, "a.ts") != "begin();\n" || textOf(t, root, "b.ts") != sample.wantB {
				t.Errorf("unexpected files: %q, %q", textOf(t, root, "a.ts"), textOf(t, root, "b.ts"))
			}
		})
	}
}

func TestMaintSharedRewriteDoesNotMoveToAnIdenticalNeighbor(t *testing.T) {
	const file = "a.ts"
	first := replace(file, 1, "one();", "begin();")
	for name, sample := range map[string]struct {
		secondLine int
		after      string
		text       string
		outcome    string
		code       int
	}{
		"same site":        {1, "begin();", "begin();\none();\n", "applied a; alreadyApplied b; failed ", 0},
		"conflicting edit": {1, "other();", "begin();\none();\n", "applied a; alreadyApplied ; failed b", 2},
		"distinct sites":   {2, "begin();", "begin();\nbegin();\n", "applied a,b; alreadyApplied ; failed ", 0},
	} {
		t.Run(name, func(t *testing.T) {
			root := project(t, map[string]string{file: "one();\none();\n"})
			second := replace(file, sample.secondLine, "one();", sample.after)
			findings := inFiles(file, fixOf("a", first), fixOf("b", second))
			code, stdout, err := checkerCase{checker: maintCommand, options: named("a,b")}.run(t, root, findings...)
			if err != nil || code != sample.code || outcomes(t, stdout) != sample.outcome {
				t.Errorf("exit %d, %v\n%s", code, err, stdout)
			}
			if text := textOf(t, root, file); text != sample.text {
				t.Errorf("%s changed to %q", file, text)
			}
		})
	}
}

func TestMaintTracksSharedRewriteAcrossAnEarlierInsertion(t *testing.T) {
	const file = "a.ts"
	root := project(t, map[string]string{file: "start();\none();\none();\n"})
	shared := replace(file, 2, "one();", "begin();")
	insert := replace(file, 1, "start();", "start();\nextra();")
	findings := inFiles(file, fixOf("a", shared), fixOf("b", insert), fixOf("c", shared))
	code, stdout, err := checkerCase{checker: maintCommand, options: named("a,b,c")}.run(t, root, findings...)
	if err != nil || code != 0 || outcomes(t, stdout) != "applied a,b; alreadyApplied c; failed " {
		t.Errorf("exit %d, %v\n%s", code, err, stdout)
	}
	if text := textOf(t, root, file); text != "start();\nextra();\nbegin();\none();\n" {
		t.Errorf("%s changed to %q", file, text)
	}
}

func TestCheckerFixKeepsWhatItCannotFix(t *testing.T) {
	root := project(t, map[string]string{"package.json": "{}", "bytes.ts": "one();\n// \xff\n", "a.ts": "\ufeffone();\r\ntwo();\n", "linked.ts": "one();\n"})
	if err := os.Link(filepath.Join(root, "linked.ts"), filepath.Join(root, "alias.ts")); err != nil {
		t.Skip(err)
	}
	fix := func(id, file string) *jsv.Object {
		return inFiles(file, fixOf(id, replace(file, 1, "one();", "begin();")))[0]
	}
	marked := fixOf("bom", replace("a.ts", 1, "\ufeffone();", "\ufeffbegin();"))
	code, stdout, err := checkerCase{checker: "perf", options: named("bytes,linked,bom")}.run(t, root, fix("bytes", "bytes.ts"), fix("linked", "linked.ts"), inFiles("a.ts", marked)[0])
	if err != nil || code != 2 || outcomes(t, stdout) != "applied bom; alreadyApplied ; failed bytes,linked" ||
		!strings.Contains(stdout, "bytes.ts") || !strings.Contains(stdout, "hard-linked") {
		t.Errorf("exit %d, %v\n%s", code, err, stdout)
	}
	for name, wanted := range map[string]string{"bytes.ts": "one();\n// \xff\n", "linked.ts": "one();\n", "a.ts": "\ufeffbegin();\r\ntwo();\n"} {
		if text := textOf(t, root, name); text != wanted {
			t.Errorf("%s is %q", name, text)
		}
	}
}

func TestCheckerFixAsks(t *testing.T) {
	const source = "one();\ntwo();\nthree();\n"
	findings := func() []*jsv.Object {
		return inFiles("a.ts", fixOf("a", replace("a.ts", 1, "one();", "ONE();")), fixOf("b", replace("a.ts", 2, "two();", "TWO();")),
			marked(fixOf("c", replace("a.ts", 3, "three();", "THREE();")), reviewMark))
	}
	for name, sample := range map[string]struct {
		options, answers, text, summary string
		terminal                        bool
	}{
		"yes leaves review-marked fixes": {unformatted + `,"yes":true`, "", "ONE();\nTWO();\nthree();\n",
			"\nApplied 2 of 2 automatic fix(es); 1 fix(es) require individual review.\n", false},
		"each answer": {unformatted, "n\ny\nn\n", "one();\nTWO();\nthree();\n", "\nApplied 1 of 3 automatic fix(es).\n", true},
		"all still asks about a review-marked fix": {unformatted, "a\ny\n", "ONE();\nTWO();\nTHREE();\n", "\nApplied 3 of 3 automatic fix(es).\n", true},
		"quit":                 {unformatted, "y\nq\n", "ONE();\ntwo();\nthree();\n", "\nApplied 1 of 3 automatic fix(es).\n", true},
		"the end of the input": {unformatted, "", source, "\nApplied 0 of 3 automatic fix(es).\n", true},
	} {
		for _, checker := range []string{"rel", maintCommand} {
			t.Run(checker+" "+name, func(t *testing.T) {
				root := project(t, map[string]string{"package.json": "{}", "a.ts": source})
				code, stdout, err := checkerCase{checker: checker, options: sample.options, answers: sample.answers, terminal: sample.terminal}.run(t, root, findings()...)
				if err != nil || code != 0 || !strings.Contains(stdout, sample.summary) {
					t.Errorf("exit %d, %v\n%s", code, err, stdout)
				}
				if text := textOf(t, root, "a.ts"); text != sample.text {
					t.Errorf("a.ts %q", text)
				}
			})
		}
	}
	for _, checker := range []string{"rel", maintCommand} {
		root := project(t, map[string]string{"package.json": "{}", "a.ts": source})
		if _, stdout, err := (checkerCase{checker: checker}).run(t, root, findings()...); err == nil || err.Error() != needsTerminal || stdout != "" {
			t.Errorf("%s without a terminal: %q, %v", checker, stdout, err)
		}
		if code, _, err := (checkerCase{checker: checker}).run(t, root); err != nil || code != 0 {
			t.Errorf("%s with nothing to fix: exit %d, %v", checker, code, err)
		}
		refuse := func(findings []*jsv.Object) error { return fmt.Errorf("refused %s", ids(findings)) }
		if _, _, err := (checkerCase{checker: checker, options: named("a"), confirm: refuse}).run(t, root, findings()...); err == nil || err.Error() != "refused a" {
			t.Errorf("%s confirm: %v", checker, err)
		}
		if text := textOf(t, root, "a.ts"); text != source {
			t.Errorf("%s wrote %q", checker, text)
		}
	}
}

func TestCheckerFixHoldsBack(t *testing.T) {
	root := project(t, map[string]string{"package.json": "{}", "a.ts": "var one = 1;\n"})
	change := replace("a.ts", 1, "var one = 1;", "let one = 1;")
	judged, whitelist, media := fixOf("judged", change), fixOf("whitelist", change), jsv.NewObject(jsv.Member{Key: "id", Value: "media"})
	judged.Set("contextualReason", "Agent verdict: kept on purpose")
	whitelist.Set("ruleId", whitelistRule)
	media.Set("ruleId", autoplayRule)
	media.Set("contextualReason", "Playback controls are present. Review whether the media should start by itself.")
	for checker, sample := range map[string]struct {
		finding *jsv.Object
		stdout  string
	}{
		"rel":        {judged, "1 fix(es) require individual review."},
		maintCommand: {judged, "1 fix(es) require individual review."},
		secCommand:   {whitelist, "1 validation whitelist finding(s) require individual review.\n"},
		a11yCommand:  {media, "1 fix(es) require individual review."},
	} {
		_, stdout, err := checkerCase{checker: checker, options: unformatted + `,"yes":true`}.run(t, root, inFiles("a.ts", sample.finding)...)
		if err != nil || !strings.Contains(stdout, sample.stdout) || textOf(t, root, "a.ts") != "var one = 1;\n" {
			t.Errorf("%s: %v\n%s", checker, err, stdout)
		}
	}
	t.Setenv(safeOnlyVariable, "1")
	safe := fixOf("safe", change)
	safe.Object("fix").Set("safety", "safe")
	for name, sample := range map[string]struct {
		only     []string
		findings []*jsv.Object
		refused  bool
	}{
		"a safe fix": {[]string{"safe", "safe"}, []*jsv.Object{safe, judged}, false}, "another fix": {[]string{"judged"}, []*jsv.Object{judged}, true},
		"an id that is gone": {[]string{"safe", "gone"}, []*jsv.Object{safe}, true}, "no ids": {nil, []*jsv.Object{safe}, true},
	} {
		if err := (&checkerFix{only: sample.only, findings: sample.findings}).requireSafe(); (err != nil) != sample.refused {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCheckerFixNotesRelocations(t *testing.T) {
	for _, checker := range []string{"perf", maintCommand} {
		for name, sample := range map[string]struct {
			findings []*jsv.Object
			note     string
		}{
			"moved since the scan":    {[]*jsv.Object{fixOf("a", replace("a.ts", 2, "three();", "end();"))}, "  Note: edited a.ts:3 instead of the reported line 2: three();\n"},
			"moved by an earlier fix": {[]*jsv.Object{fixOf("b", replace("a.ts", 1, "one();", "zero();\none();")), fixOf("a", replace("a.ts", 3, "three();", "end();"))}, "  Note: edited a.ts:4 instead of the reported line 3: three();\n"},
			"in place":                {[]*jsv.Object{fixOf("a", replace("a.ts", 3, "three();", "end();"))}, ""},
		} {
			root := project(t, map[string]string{"package.json": "{}", "a.ts": "one();\ntwo();\nthree();\n"})
			_, stdout, err := checkerCase{checker: checker, options: unformatted + `,"yes":true`}.run(t, root, inFiles("a.ts", sample.findings...)...)
			if err != nil || strings.Contains(stdout, "Note: edited") != (sample.note != "") || !strings.Contains(stdout, sample.note) {
				t.Errorf("%s, %s: %v\n%s", checker, name, err, stdout)
			}
		}
	}
}

func TestMaintFixInAScope(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	const before, after = "before\n", "after\n"
	for name, sample := range map[string]struct {
		options, extra, answers string
		a, b                    string
		code                    int
	}{
		"both ids":                          {named("a,b"), "", "", after, after, 0},
		"an unknown id stops the others":    {named("a,unknown"), "", "", before, before, 2},
		"an edit to review keeps its lines": {named("a,b"), selectionMark, "", before, before, 2},
		"an automatic run goes round it":    {unformatted + `,"yes":true`, reviewMark, "", before, after, 2},
		"q keeps the approved":              {unformatted, "", "y\nq\n", after, before, 0},
	} {
		t.Run(name, func(t *testing.T) {
			root := project(t, map[string]string{"package.json": "{}", "a.txt": "old\n", "b.txt": "old\n"})
			gitIn(t, root, "init", "-q")
			gitIn(t, root, "add", "-A")
			gitIn(t, root, "commit", "-q", "-m", "base")
			put(t, before, root, "a.txt")
			put(t, before, root, "b.txt")
			gitIn(t, root, "add", "-A")
			change := func(file string) edit.Change { return replace(file, 1, "before", "after") }
			findings := []*jsv.Object{fixOf("a", change("a.txt")), fixOf("b", change("b.txt"))}
			if sample.extra != "" {
				findings = append(findings, marked(fixOf("extra", change("a.txt")), sample.extra))
			}
			code, stdout, err := checkerCase{checker: maintCommand, options: sample.options + `,"staged":true`, answers: sample.answers, terminal: true}.run(t, root, inFiles("a.txt", findings...)...)
			if err != nil || code != sample.code || textOf(t, root, "a.txt") != sample.a || textOf(t, root, "b.txt") != sample.b {
				t.Errorf("exit %d, %v, a %q, b %q\n%s", code, err, textOf(t, root, "a.txt"), textOf(t, root, "b.txt"), stdout)
			}
		})
	}
}

func TestTrackedFormatting(t *testing.T) {
	root := project(t, map[string]string{"a.ts": "const a = 'x'\nconst b = 'y'\nconst c = 'z'\nconst d = 'w'\n", "linked.ts": "const c = \"z\";\n"})
	tracker := newWriteTracker(root)
	change := replace("a.ts", 2, "const b = 'q'", "const b = \"y\";")
	put(t, "const a = 'x'\nconst b = \"y\";\nconst c = 'z'\nconst d = 'w'\n", root, "a.ts")
	recorded, linked := change.Object(), replace("linked.ts", 1, "const c = 'q'", "const c = \"z\";")
	tracker.record([]writtenChange{{change, recorded}, {linked, linked.Object()}})
	if err := os.Link(filepath.Join(root, "linked.ts"), filepath.Join(root, "alias.ts")); err != nil {
		t.Skip(err)
	}
	tracker.format(root, "", func(note string) { t.Log(note) })
	if text := textOf(t, root, "a.ts"); text != "const a = 'x'\nconst b = 'y'\nconst c = 'z'\nconst d = 'w'\n" {
		t.Errorf("a.ts %q", text)
	}
	if after := recorded.Str("after"); after != "const b = 'y'" {
		t.Errorf("recorded %q", after)
	}
	if text := textOf(t, root, "linked.ts"); text != "const c = \"z\";\n" {
		t.Errorf("a file with two names was written: %q", text)
	}
}

// A checker can be given one file, and its fixes may be written where the project of that file is.
func TestRepositoriesOfNamedFiles(t *testing.T) {
	root := project(t, map[string]string{"plain/app.ts": "", "owned/package.json": "{}", "owned/src/app.ts": "", "owned/src/tsconfig.json": "{}"})
	for named, expected := range map[string]string{"plain/app.ts": "plain", "plain": "plain", "owned/src/app.ts": "owned", "owned/src": "owned"} {
		if found := repositoriesOf(root, []string{named}); len(found) != 1 || found[0] != filepath.Join(root, expected) {
			t.Errorf("%s: %v", named, found)
		}
	}
}
