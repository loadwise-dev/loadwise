package finish

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

func TestMaintChangedGuidanceFollowsEnforcement(t *testing.T) {
	for _, example := range []struct {
		ruleID string
		all    bool
		code   int
	}{
		{"unused-import", false, 0},
		{"unused-import", true, 1},
		{"folder-boundary", false, 1},
	} {
		env := dismissalEnv(t, "app.ts", "import { setup } from './setup';\n")
		report := jsv.NewObject(jsv.Member{Key: "mode", Value: "source"})
		SetFindings(report, []*jsv.Object{dismissalSite("app.ts", example.ruleID, 1)})
		outcome := env.FinishMaint(MaintRun{
			Report: report, Root: env.Cwd, Settings: NewSettings(env, SettingsInput{}),
			ChangedLines: true, FailOnAll: example.all,
			Output: text.MaintOptions{Format: "text", Values: text.MaintValues{Staged: true}},
		})
		if outcome.Code != example.code || !strings.Contains(outcome.Stdout, example.ruleID) ||
			strings.Contains(outcome.Stdout, "commit again") != (example.code == 1) ||
			strings.Contains(outcome.Stdout, "do not affect the exit code") != (example.code == 0) {
			t.Errorf("%s failOnAll=%t: exit %d, output:\n%s", example.ruleID, example.all, outcome.Code, outcome.Stdout)
		}
	}
}
