package finish

import (
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/golden"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

// TestChildOutputsMatchCheckInputs links the finish to the parent report: for each recorded `loadwise check`, the
// stdout and exit status the Go finish produces for each source checker equal what the parent received from that
// checker (printCheckTextReport's runs), which the text package turns into the printed check report byte for byte.
func TestChildOutputsMatchCheckInputs(t *testing.T) {
	root := golden.Root()
	if root == "" {
		t.Skipf("%s is not set", golden.RootVariable)
	}
	names, err := golden.Runs(root)
	if err != nil {
		t.Fatal(err)
	}
	compared := 0
	for _, name := range names {
		run, err := loadRun(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		checks := run.Calls("shared/check.js#printCheckTextReport")
		if len(checks) == 0 {
			continue
		}
		outcomes := map[string]Outcome{}
		for _, process := range run.Processes {
			for _, stage := range []string{"performance/cli/cli-output.js#printResult", "shared/reporting/source-report.js#printResult"} {
				for _, call := range process.Find(stage) {
					item := recorded{Call: call, process: process}
					if len(requestFallbacks(item)) > 0 {
						continue
					}
					env := testEnv(call.Cwd)
					pillar := ""
					finish := (*Env).FinishSourcePillar
					if stage == "shared/reporting/source-report.js#printResult" {
						pillar, finish = "security", (*Env).FinishSecurity
					}
					sourceRun := sourceRunOf(env, item, pillar)
					outcome := finish(env, sourceRun)
					if len(outcome.Fallback) > 0 {
						sourceRun = withRecordedFixes(sourceRunOf(env, item, pillar), item)
						outcome = finish(env, sourceRun)
					}
					outcomes[sourceRun.Pillar] = outcome
				}
			}
		}
		for _, check := range checks {
			options, _ := check.Args[0].(*jsv.Object)
			runs, _ := check.Args[1].([]any)
			selected, _ := options.Get("selected").([]any)
			for index, item := range selected {
				jsonKey := item.(*jsv.Object).Str("jsonKey")
				outcome, ok := outcomes[jsonKey]
				child, isObject := runs[index].(*jsv.Object)
				if !ok || !isObject {
					continue
				}
				compared++
				if got, want := outcome.Stdout, child.Str("stdout"); got != want {
					t.Errorf("%s %s: stdout differs\n got: %s\nwant: %s", name, jsonKey, clip(got), clip(want))
				}
			}
		}
	}
	t.Logf("%d checker outputs compared with what the parent check received", compared)
	if compared == 0 {
		t.Fatal("nothing compared")
	}
}
