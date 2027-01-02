package checkrun

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

func TestPoolTransactionCheckoutRequiresStableReceiver(t *testing.T) {
	const file = "transfer.ts"
	const ruleID = "pg-transaction-on-pool"
	for _, sample := range []struct {
		name, receiver, middle string
		shared                 bool
	}{
		{"root reassigned", "db.pool", "db = next;", false},
		{"intermediate reassigned", "db.session.pool", "db.session = next;", false},
		{"var loop", "db.session.pool", "for (var db of others) {}", false},
		{"alias write", "db.session.pool", "const alias = db; alias.session = next;", false},
		{"session alias write", "db.session.pool", "const session = db.session; session.pool = next;", false},
		{"session alias unrelated", "db.session.pool", "const session = db.session; session.audit = next;", true},
		{"session binding", "db.session.pool", "const { session } = db; session.pool = next;", false},
		{"session binding unrelated", "db.session.pool", "const { session } = db; session.audit = next;", true},
		{"assign pool", "db.session.pool", "Object.assign(db.session, { pool: next });", false},
		{"assign other", "db.session.pool", "Object.assign(db.session, { audit: next });", true},
		{"literal key", "db", "log({ db: 'primary' });", true},
		{"shorthand value", "db", "log({ db });", false},
		{"computed key", "db", "log({ [db]: 'primary' });", false},
		{"explicit value", "db", "log({ db: db });", false},
		{"nested prefix", "db.region.session.pool", "const region = db.region; region.session.pool = next;", false},
		{"nested prefix unrelated", "db.region.session.pool", "const region = db.region; region.other.pool = next;", true},
		{"switch shadow", "db.session.pool", "switch(kind) { case 1: const db = next; await db.session.pool.query('SELECT 1'); }", false},
		{"stable", "db.session.pool", "db.session.count += 1;", true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			query := "  await " + sample.receiver + "."
			project := writeProject(t, map[string]string{
				"package.json": "{}",
				file: "async function transfer(db, next) {\n" + query + "query('BEGIN');\n  " +
					sample.middle + "\n" + query + "query('COMMIT');\n}",
			})
			env := StandaloneEnv(project)
			registry := source.BuildersWith(env.SourceBuilderOptions())
			begin, commit := findingObj(ruleID, file, 2), findingObj(ruleID, file, 4)
			begin.Set("column", float64(len(query)+1))
			commit.Set("column", float64(len(query)+1))
			report := jsv.NewObject()
			finish.SetFindings(report, []*jsv.Object{begin, commit})
			expanded := false
			env.FinishSourcePillar(finish.SourceRun{
				Settings: finish.NewSettings(env, finish.SettingsInput{}),
				Pillar:   "reliability", Result: report, IncludeContextual: &expanded,
				Output: text.SourceOptions{Format: "json"},
				AttachFixes: func(findings []*jsv.Object) string {
					return sitefix.AttachSource(findings, env.Loader(), registry, sitefix.Options{})
				},
			})
			want := []*jsv.Object{begin, commit}
			if sample.shared {
				want = want[:1]
			}
			if !slices.Equal(finish.Findings(report), want) || begin.Str("id") == "" ||
				commit.Str("id") == "" || begin.Str("id") == commit.Str("id") {
				t.Fatal("lost independent boundaries or failed to consolidate a shared repair")
			}
			if (begin.Object("fix") != nil) != sample.shared || (commit.Object("fix") != nil) != sample.shared {
				t.Fatal("unexpected checkout repair availability")
			}
		})
	}
}
