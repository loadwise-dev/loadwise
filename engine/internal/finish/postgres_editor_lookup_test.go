package finish

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestEditorPostgresLookupWithAnotherORMTagOnSameLine(t *testing.T) {
	const line = "for (const id of ids) { await sql`SELECT * FROM users WHERE id = ${id}`; await sql`SELECT * FROM posts WHERE id = ${id} AND published = ${active}`; }"
	env := dismissalEnv(t, "app.ts", line)
	store := NewDismissals(env, env.Cwd)
	store.Editor = true
	lookup := func(rule, message string, column int) *jsv.Object {
		finding := dismissalSite("app.ts", rule, 1)
		finding.Set("column", float64(column))
		finding.Set("message", message)
		return finding
	}
	const ormMessage = "This postgres.js query can run one database operation per item."
	first := strings.Index(line, "sql`") + 1
	orm := lookup("orm-query-in-loop", ormMessage, first)
	pg := lookup("pg-query-in-loop", "This postgres.js lookup can run once per iteration.", first)
	other := lookup("orm-query-in-loop", ormMessage, strings.LastIndex(line, "sql`")+1)
	findings := []*jsv.Object{orm, pg, other}
	store.Apply(findings, env.Cwd)
	occurrence := orm.Str("dismissalOccurrence")
	if !strings.HasPrefix(occurrence, "1/2#") || pg.Str("dismissalOccurrence") != "1/1" {
		t.Fatal("expected distinct rule-specific dismissal groups")
	}
	if got := UniquePostgresLookups(findings); !slices.Equal(got, []*jsv.Object{orm, other}) || orm.Str("dismissalOccurrence") != occurrence {
		t.Fatal("expected one finding per tag with the original ORM dismissal identity")
	}
	writeDismissals(t, env.Cwd, `[{"file":"app.ts","ruleId":"orm-query-in-loop","lineText":"`+line+`","occurrence":"`+occurrence+`"}]`)
	NewDismissals(env, env.Cwd).Apply(findings, env.Cwd)
	if orm.Str("contextualReason") == "" || other.Str("contextualReason") != "" || pg.Str("contextualReason") != "" {
		t.Fatal("expected the retained occurrence to dismiss only the first ORM tag")
	}
}

func TestEditorPostgresLookupsOnIdenticalLinesStayDistinct(t *testing.T) {
	const line = "sql`SELECT * FROM users WHERE id = ${id}`;"
	env := dismissalEnv(t, "app.ts", line+"\n"+line)
	store := NewDismissals(env, env.Cwd)
	store.Editor = true
	orm := dismissalSite("app.ts", "orm-query-in-loop", 1)
	orm.Set("message", "This postgres.js query can run one database operation per item.")
	pg := dismissalSite("app.ts", "pg-query-in-loop", 2)
	pg.Set("message", "This postgres.js lookup can run once per iteration.")
	findings := []*jsv.Object{orm, pg}
	store.Apply(findings, env.Cwd)
	if !slices.Equal(UniquePostgresLookups(findings), findings) {
		t.Fatal("identical line text at a different location does not identify the same tag")
	}
}
