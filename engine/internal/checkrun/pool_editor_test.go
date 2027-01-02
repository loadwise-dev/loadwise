package checkrun

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

func TestPoolTransactionStaysGroupedInEditor(t *testing.T) {
	const file = "orders.ts"
	const transfer = "async function transfer(pool) {\n  await pool.query('BEGIN');\n  await pool.query('COMMIT');\n}\n"
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, file), []byte(transfer), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, editor := range []bool{false, true} {
		env := StandaloneEnv(root)
		env.Dismissals = finish.NewDismissals(env, root)
		env.Dismissals.Editor = editor
		report := jsv.NewObject()
		boundary := func(line float64) *jsv.Object {
			finding := findingObj("pg-transaction-on-pool", file, line)
			finding.Set("column", 14.0)
			return finding
		}
		finish.SetFindings(report, []*jsv.Object{boundary(2), boundary(3)})
		registry := source.BuildersWith(env.SourceBuilderOptions())
		expanded := false
		outcome := env.FinishSourcePillar(finish.SourceRun{
			Pillar: "reliability", Result: report, IncludeContextual: &expanded,
			Settings: finish.NewSettings(env, finish.SettingsInput{}),
			Output:   text.SourceOptions{Format: "json"},
			AttachFixes: func(findings []*jsv.Object) string {
				return sitefix.AttachSource(findings, env.Loader(), registry, sitefix.Options{})
			},
		})
		got := finish.Findings(report)
		if outcome.Code != 1 || len(got) != 1 {
			t.Fatalf("editor=%t: exit %d and %d findings, want one active transaction", editor, outcome.Code, len(got))
		}
		line, _ := got[0].Int("line")
		// This contract rule is protected from editor dismissals.
		if line != 2 || got[0].Object("fix") == nil || got[0].Str("dismissalOccurrence") != "" {
			t.Errorf("editor=%t: expected the first boundary with a non-dismissible repair", editor)
		}
	}
}
