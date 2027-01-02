package finish

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

func dismissalEnv(t *testing.T, filename, text string) *Env {
	t.Helper()
	root := t.TempDir()
	flavor := nodepath.Posix
	if os.PathSeparator == '\\' {
		flavor = nodepath.Win32
	}
	return &Env{Cwd: root, Path: flavor, Sources: memorySources{filepath.Join(root, filename): text}}
}

func writeDismissals(t *testing.T, root, content string) {
	t.Helper()
	dir := filepath.Join(root, ".loadwise")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dismissed.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func dismissalSite(file, rule string, line int) *jsv.Object {
	finding := jsv.NewObject()
	finding.Set("file", file)
	finding.Set("ruleId", rule)
	finding.Set("line", float64(line))
	finding.Set("column", float64(1))
	return finding
}

func TestDismissalSelection(t *testing.T) {
	env := dismissalEnv(t, "lib/app.ts", "  call()\r\n")
	writeDismissals(t, env.Cwd, `[{"file":"lib/app.ts","ruleId":"data-access-boundary"},{"file":"lib/app.ts","ruleId":"stale"}]`)
	writeDismissals(t, filepath.Join(env.Cwd, "lib"), "\uFEFF"+`[{"file":"app.ts","ruleId":"slow","lineText":"call()"}]`)
	for _, all := range []bool{false, true} {
		env.Dismissals = NewDismissals(env, env.Cwd)
		report := jsv.NewObject()
		slow := dismissalSite("lib/app.ts", "slow", 1)
		protected := dismissalSite("lib/app.ts", "data-access-boundary", 1)
		SetFindings(report, []*jsv.Object{slow, protected})
		selected := env.SelectSourceFindings(report, SkippedRules{}, SelectOptions{IncludeContextual: &all})
		if len(selected) != 1 && !all || len(selected) != 2 && all || selected[len(selected)-1] != protected ||
			slow.Str("contextualReason") != "Dismissed in .loadwise/dismissed.json" || env.Dismissals.Count() != 1 || len(env.Dismissals.Unused()) != 2 {
			t.Errorf("all=%t: %s, unused %v, count %d", all, jsv.MustStringify(report, 0), env.Dismissals.Unused(), env.Dismissals.Count())
		}
	}
}

func TestDismissalRepeatedLines(t *testing.T) {
	const group = "4f9b2900179cda32c9d558b9dd6f559d241f857279c1cd419c6799ed4f410fb5"
	env := dismissalEnv(t, "app.ts", "call()\n\ncall()")
	writeDismissals(t, env.Cwd, `[{"file":"app.ts","ruleId":"slow","lineText":"call()\nloadwise-occurrence:2/2#`+group+`"},{"file":"app.ts","ruleId":"slow","lineText":"call()"}]`)
	env.Dismissals = NewDismissals(env, env.Cwd)
	first, second := dismissalSite("app.ts", "slow", 1), dismissalSite("app.ts", "slow", 3)
	env.Dismissals.Apply([]*jsv.Object{second, first}, env.Cwd)
	if first.Str("contextualReason") != "" || second.Str("contextualReason") == "" || len(env.Dismissals.Unused()) != 1 {
		t.Fatalf("first %s second %s unused %v", first.Str("contextualReason"), second.Str("contextualReason"), env.Dismissals.Unused())
	}
}

func TestDismissalBeforeChangedLinesAndBaseline(t *testing.T) {
	const group = "4f9b2900179cda32c9d558b9dd6f559d241f857279c1cd419c6799ed4f410fb5"
	env := dismissalEnv(t, "app.ts", "call()\n\ncall()")
	writeDismissals(t, env.Cwd, `[{"file":"app.ts","ruleId":"slow","lineText":"call()","occurrence":"2/2#`+group+`"}]`)
	for _, all := range []bool{false, true} {
		env.Dismissals = NewDismissals(env, env.Cwd)
		report := jsv.NewObject()
		report.Set("mode", "source")
		first, second := dismissalSite("app.ts", "slow", 1), dismissalSite("app.ts", "slow", 3)
		SetFindings(report, []*jsv.Object{first, second})
		baselineCalled := false
		outcome := env.FinishMaint(MaintRun{
			Report: report, Root: env.Cwd, Settings: NewSettings(env, SettingsInput{}),
			IncludeContextual: all, FailOnAll: true, ChangedLines: true,
			FilterFindings: func(findings []*jsv.Object) []*jsv.Object {
				return append(findings[:0], findings[1:]...)
			},
			Baseline: func(scoped *jsv.Object, findings []*jsv.Object) BaselineResult {
				baselineCalled = true
				shown := Findings(scoped)
				if all && (len(shown) != 1 || shown[0] != second) || !all && len(shown) != 0 {
					t.Errorf("unexpected scoped report: %v", shown)
				}
				if all && (len(findings) != 2 || findings[0] != first || findings[1] != second) || !all && len(findings) != 0 {
					t.Errorf("unexpected baseline input including unchanged reservations: %v", findings)
				}
				return BaselineResult{Findings: findings, Note: &text.Baseline{}}
			},
			Output: text.MaintOptions{Format: "json"},
		})
		if !baselineCalled || outcome.Code != 0 || env.Dismissals.Count() != 1 || strings.Contains(outcome.Stdout, dismissalReason) != all {
			t.Errorf("all=%t: %+v", all, outcome)
		}
		shown := Findings(report)
		if all && (len(shown) != 1 || shown[0] != second) || !all && len(shown) != 0 || report.Get("baselineHidden") != float64(0) {
			t.Errorf("reservation leaked into the report: %v, hidden %v", shown, report.Get("baselineHidden"))
		}
	}
	// A hidden, dismissed occurrence outside the diff must not claim a baseline entry.
	env.Dismissals = NewDismissals(env, env.Cwd)
	report := jsv.NewObject()
	report.Set("mode", "source")
	first, second := dismissalSite("app.ts", "slow", 1), dismissalSite("app.ts", "slow", 3)
	SetFindings(report, []*jsv.Object{first, second})
	outcome := env.FinishMaint(MaintRun{
		Report: report, Root: env.Cwd, Settings: NewSettings(env, SettingsInput{}),
		FailOnAll: true, ChangedLines: true,
		FilterFindings: func(findings []*jsv.Object) []*jsv.Object { return findings[:1] },
		Baseline: func(_ *jsv.Object, findings []*jsv.Object) BaselineResult {
			if len(findings) != 1 || findings[0] != first {
				t.Errorf("dismissed copy reached baseline: %v", findings)
			}
			return BaselineResult{Note: &text.Baseline{Hidden: 1}}
		},
		Output: text.MaintOptions{Format: "json"},
	})
	if outcome.Code != 0 || env.Dismissals.Count() != 1 || len(Findings(report)) != 0 || report.Get("baselineHidden") != float64(1) {
		t.Errorf("changed copy should match the baseline: %+v", outcome)
	}
}

func TestDismissalMalformed(t *testing.T) {
	for _, content := range []string{"{", strings.Repeat(" ", 4*1024*1024) + "[]", `[{"file":"app.ts","ruleId":"slow"},{"file":"app.ts","ruleId":"slow","lineText":false}]`} {
		env := dismissalEnv(t, "app.ts", "call()")
		writeDismissals(t, env.Cwd, content)
		store := NewDismissals(env, env.Cwd)
		store.Apply([]*jsv.Object{dismissalSite("app.ts", "slow", 1)}, env.Cwd)
		if store.Count() != 0 || len(store.Warnings()) != 1 {
			t.Errorf("count %d, warnings %v", store.Count(), store.Warnings())
		}
	}
}

func TestDismissalUnusedLocations(t *testing.T) {
	env := dismissalEnv(t, "app.ts", "call()")
	writeDismissals(t, env.Cwd, `[
 {"file":"app.ts","ruleId":"slow","lineText":"changed()"},
 {"file":"app.ts","ruleId":"prisma-transaction-client-escape"},
 {"file":"app.ts","ruleId":"other"}
]`)
	store := NewDismissals(env, env.Cwd)
	store.Apply([]*jsv.Object{dismissalSite("app.ts", "slow", 1), dismissalSite("app.ts", "prisma-transaction-client-escape", 1), dismissalSite("app.ts", "other", 1)}, env.Cwd)
	unused := store.Unused()
	if store.Count() != 1 || len(unused) != 2 || unused[0].Line != 2 || unused[1].Line != 3 {
		t.Errorf("count %d unused %+v", store.Count(), unused)
	}
}

func TestDismissalWindowsCase(t *testing.T) {
	env := dismissalEnv(t, "app.ts", "call()\ncall()")
	if !env.Path.IsWindows() {
		t.Skip("native Windows paths only")
	}
	writeDismissals(t, env.Cwd, `[{"file":"APP.ts","ruleId":"slow","lineText":"call()"},{"file":"APP.ts","ruleId":"whole"}]`)
	store := NewDismissals(env, env.Cwd)
	store.Apply([]*jsv.Object{dismissalSite("app.ts", "slow", 1), dismissalSite("APP.ts", "slow", 2), dismissalSite("app.ts", "whole", 1)}, env.Cwd)
	if store.Count() != 1 || len(store.Unused()) != 1 {
		t.Errorf("duplicate lines must stay visible, whole file must match: %+v", store.Unused())
	}
}

func TestDismissalEditorOccurrence(t *testing.T) {
	// Values the editor diagnostics give for these occurrences.
	const scoped = "c89be0c21882e3ccebcdbdea4735fc040f4942b2ff24c2dbdaf34a932db95a05"
	const plain = "d14d8d8bed8e92d7a4147496abe8ab254c75c89f26a09c03b9522cf254948897"
	for _, test := range []struct {
		file, text, digest string
		first, second      int
	}{
		{"app.ts", "function first(){\n\ncall()\n\n}\nfunction second(){\n\ncall()\n\n}", scoped, 3, 8},
		{"app.py", "def first():\n\n call()\n\ndef second():\n\n call()\n", scoped, 3, 7},
		{"app.html", "call()\n\ncall()", plain, 1, 3},
	} {
		t.Run(test.file, func(t *testing.T) {
			env := dismissalEnv(t, test.file, test.text)
			writeDismissals(t, env.Cwd, `[{"file":"`+test.file+`","ruleId":"slow","lineText":"call()","occurrence":"1/2#`+test.digest+`"}]`)
			store := NewDismissals(env, env.Cwd)
			first := dismissalSite(test.file, "slow", test.first)
			second := dismissalSite(test.file, "slow", test.second)
			store.Editor = true
			store.Apply([]*jsv.Object{second, first}, env.Cwd)
			if first.Str("dismissalOccurrence") != "1/2#"+test.digest || second.Str("dismissalOccurrence") != "2/2#"+test.digest || first.Str("contextualReason") != "" {
				t.Fatalf("editor first=%s second=%s", jsv.MustStringify(first, 0), jsv.MustStringify(second, 0))
			}
			store.Editor = false
			store.Apply([]*jsv.Object{first, second}, env.Cwd)
			if first.Str("contextualReason") == "" || second.Str("contextualReason") != "" {
				t.Errorf("wrong occurrence hidden")
			}
		})
	}
}
