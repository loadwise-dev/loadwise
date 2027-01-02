package fix

import (
	"io"
	"os"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestPostgresLookupFixSelection(t *testing.T) {
	const pg = "pg-query-in-loop"
	const orm = "orm-query-in-loop"
	root := project(t, map[string]string{
		"package.json":                       `{"name":"people","private":true,"dependencies":{"postgres":"3.4.0"}}`,
		"node_modules/postgres/package.json": `{"name":"postgres","types":"index.d.ts"}`,
		"node_modules/postgres/index.d.ts": `
			export interface Sql { (template: TemplateStringsArray, ...args: unknown[]): Promise<{id: number}[]> }
			export default function postgres(): Sql;`,
		"people.ts": `import postgres from "postgres";
			const sql = postgres();
			export async function lookup(ids: number[]) {
				for (const id of ids) await ` + "sql`select * from users where id = ${id}`" + `;
			}`,
	})
	session := &Session{Cwd: root, Stdout: io.Discard, Stderr: io.Discard}
	request := &command{selected: []string{"perf"}, rules: []string{pg}, allFindings: true, json: true}
	scanned, _, err := session.scanFindings(request)
	if err != nil {
		t.Fatal(err)
	}
	selectRule := func(rules []string, want string) string {
		t.Helper()
		request.rules = rules
		selected, err := request.selectedOf(scanned)
		if err != nil || len(selected) != 1 || selected[0].Str("ruleId") != want {
			t.Fatalf("select %v: %s, %v", rules, ids(selected), err)
		}
		return selected[0].Str("id")
	}
	pgID := selectRule([]string{pg}, pg)
	ormID := selectRule([]string{pg, orm}, orm)
	if pgID == "" || ormID == "" || pgID == ormID {
		t.Fatalf("missing distinct IDs: %q, %q", pgID, ormID)
	}
	request.ids = []string{pgID, ormID}
	if both, err := request.selectedOf(scanned); err != nil || len(both) != 2 {
		t.Fatalf("explicit IDs: %s, %v", ids(both), err)
	}

	t.Setenv("LOADWISE_FIX_SCAN", "1")
	for _, only := range []string{"", pgID} {
		args := []string{"perf", "--fix", "--include-contextual"}
		want := ormID
		if only != "" {
			args = append(args, "--only", only)
			want = only
		}
		result, err := checkrun.RunStandalone(checkrun.Options{Cwd: root, Argv: args, Getenv: os.Getenv})
		if err != nil {
			t.Fatal(err)
		}
		output, err := jsv.Parse(result.Stdout)
		report, _ := output.(*jsv.Object)
		if err != nil || report == nil || report.Object("fixScan") == nil {
			t.Fatalf("standalone: %v %s %s", err, result.Stderr, result.Stdout)
		}
		var lookups []*jsv.Object
		for _, finding := range finish.Findings(report.Object("fixScan")) {
			if rule := finding.Str("ruleId"); rule == pg || rule == orm {
				lookups = append(lookups, finding)
			}
		}
		if len(lookups) != 1 || lookups[0].Str("id") != want {
			t.Fatalf("standalone wanted %s, got %s", want, ids(lookups))
		}
	}
}
