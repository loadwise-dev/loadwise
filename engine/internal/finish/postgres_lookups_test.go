package finish

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

func TestPostgresLookupsRequireTheSameTag(t *testing.T) {
	lookup := func(file, ruleID string, column float64) *jsv.Object {
		finding := dismissalSite(file, ruleID, 3)
		finding.Set("column", column)
		finding.Set("message", "This postgres.js lookup can run once per iteration.")
		return finding
	}
	orm := lookup("app.ts", "orm-query-in-loop", 12)
	orm.Set("message", "This postgres.js query can run one database operation per item.")
	duplicate := lookup("app.ts", "pg-query-in-loop", 12)
	next := lookup("app.ts", "pg-query-in-loop", 60)
	another := lookup("other.ts", "pg-query-in-loop", 12)
	unknown := lookup("app.ts", "pg-query-in-loop", 0)
	different := lookup("app.ts", "pg-query-in-loop", 12)
	different.Set("message", "A pool.query call in a loop.")
	input := []*jsv.Object{orm, duplicate, next, another, unknown, different}
	want := []*jsv.Object{orm, next, another, unknown, different}
	if got := UniquePostgresLookups(input); !slices.Equal(got, want) {
		t.Fatalf("expected only the same tag to be merged, got %d findings", len(got))
	}
	for field, value := range map[string]any{
		"level": "error", "severity": "warning", "impactLevel": "high",
		"confidence": "confirmed", "confidenceReason": "caller proof",
		"impact": jsv.NewObject(), "hotPath": jsv.NewObject(), "fix": jsv.NewObject(),
		"contextualReason": "Reviewed separately",
	} {
		changed := duplicate.Clone()
		changed.Set(field, value)
		if got := UniquePostgresLookups([]*jsv.Object{orm, changed}); len(got) != 2 {
			t.Errorf("lost distinct %s", field)
		}
	}
}

func TestPostgresTaggedLookupAfterSelection(t *testing.T) {
	const ormRule = "orm-query-in-loop"
	const pgRule = "pg-query-in-loop"
	env := dismissalEnv(t, "app.ts", "for (const id of ids) await sql`SELECT * FROM users WHERE id = ${id}`;\n")
	for _, mode := range []string{"combined", "hidden", "ignore orm", "ignore pg", "explicit IDs", "configured levels"} {
		t.Run(mode, func(t *testing.T) {
			report := jsv.NewObject()
			report.Set("scannedFiles", 1.0)
			orm := dismissalSite("app.ts", ormRule, 1)
			pg := dismissalSite("app.ts", pgRule, 1)
			for _, finding := range []*jsv.Object{orm, pg} {
				finding.Set("column", 29.0)
			}
			orm.Set("message", "This postgres.js query can run one database operation per item.")
			pg.Set("message", "This postgres.js lookup can run once per iteration.")
			SetFindings(report, []*jsv.Object{pg, orm})
			include := mode != "hidden"
			run := SourceRun{
				Pillar: "performance", Result: report, IncludeContextual: &include,
				Settings: NewSettings(env, SettingsInput{}),
				Output:   text.SourceOptions{Format: "json", IncludeContextual: include},
			}
			want := []*jsv.Object{orm}
			switch mode {
			case "hidden":
				want = nil
			case "ignore orm":
				run.Ignore = []string{ormRule}
				want = []*jsv.Object{pg}
			case "ignore pg":
				run.Ignore = []string{pgRule}
			case "explicit IDs":
				run.PreserveSelectedIDs = true
				want = []*jsv.Object{pg, orm}
			case "configured levels":
				levels := jsv.NewObject()
				levels.Set(ormRule, "warn")
				levels.Set(pgRule, "error")
				config := jsv.NewObject()
				config.Set("rules", levels)
				run.Settings = NewSettings(env, SettingsInput{Chain: []ConfigLayer{{Directory: env.Cwd, Config: config}}})
				want = []*jsv.Object{pg, orm}
			}
			outcome := env.FinishSourcePillar(run)
			if !slices.Equal(Findings(report), want) || orm.Str("id") == "" || pg.Str("id") == orm.Str("id") {
				t.Fatalf("unexpected identities: %s", outcome.Stdout)
			}
			if (mode == "combined" || mode == "hidden") && report.Get("contextualFindingCount") != 1.0 {
				t.Errorf("expected one contextual lookup: %s", outcome.Stdout)
			}
		})
	}
}
