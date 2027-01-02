package fix

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

const poolTransfer = `import { Pool } from "pg";
export async function first(pool: Pool) {
  await pool.query("BEGIN");
  await pool.query("SELECT 1");
  await pool.query("COMMIT");
}
`

func poolProjectBeforeCommit(t *testing.T, source string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := project(t, map[string]string{
		"package.json":                 `{"name":"transfers","private":true,"dependencies":{"pg":"8.0.0"}}`,
		"node_modules/pg/package.json": `{"name":"pg","types":"index.d.ts"}`,
		"node_modules/pg/index.d.ts":   `export class Pool { query(sql: string): Promise<unknown> }`,
		"transfer.ts":                  strings.Replace(source, "COMMIT", "SELECT 3", 1),
	})
	gitIn(t, root, "init", "-q")
	gitIn(t, root, "add", "-f", "transfer.ts", "package.json", "tsconfig.json")
	gitIn(t, root, "commit", "-q", "-m", "base")
	return root
}

func TestUnifiedFixCanSelectPoolCommitByID(t *testing.T) {
	const source = poolTransfer + `export async function second(pool: Pool) {
  await pool.query("BEGIN");
  await pool.query("SELECT 2");
  await pool.query("COMMIT");
}
`
	root := poolProjectBeforeCommit(t, source)
	put(t, source, root, "transfer.ts")
	gitIn(t, root, "add", "transfer.ts")

	session := &Session{Cwd: root, Stdout: io.Discard, Stderr: io.Discard}
	scan := func(selection string, scope ...string) []*jsv.Object {
		t.Helper()
		report, err := session.scan(scanRequest{checkers: []string{"rel"}, selection: selection, scopeArgs: scope})
		if err != nil {
			t.Fatal(err)
		}
		var boundaries []*jsv.Object
		for _, finding := range report {
			if finding.Str("ruleId") == "pg-transaction-on-pool" {
				boundaries = append(boundaries, finding)
			}
		}
		return boundaries
	}
	all, staged := scan("all"), scan("all", "--staged")
	if len(all) != 2 || len(staged) != 1 {
		t.Fatalf("expected two transactions and one staged boundary, got %s and %s", ids(all), ids(staged))
	}
	begin, commit, next := all[0].Str("id"), staged[0].Str("id"), all[1].Str("id")
	if line, _ := staged[0].Int("line"); line != 5 || commit == "" || begin == commit || staged[0].Object("fix") == nil {
		t.Fatal("expected a distinct COMMIT id with a shared repair")
	}
	t.Run("rule preview", func(t *testing.T) {
		checkPoolRulePreview(t, root, begin+","+next, commit)
	})
	report := scan(commit)
	request := &command{ids: []string{commit}}
	selected, err := request.selectedOf(report)
	if err != nil || len(selected) != 1 || ids(selected) != commit || selected[0].Object("fix") == nil {
		t.Fatalf("COMMIT selected %s: %v", ids(selected), err)
	}
	if _, err := request.selectedOf(scan(commit, "--staged")); err != nil {
		t.Fatal(err)
	}
	guard, err := NewGuard(Scope{Directory: root, Staged: true}, session.warn)
	if err != nil {
		t.Fatal(err)
	}
	classified, err := Classify(root, Selection{ByID: true, Findings: selected, Guard: guard})
	if err != nil || len(classified.OutsideScope) != 1 {
		t.Fatalf("a staged COMMIT alone must not authorize the full repair: %v", err)
	}
	request.ids = []string{commit, begin, next}
	selected, err = request.selectedOf(scan(strings.Join(request.ids, ",")))
	if err != nil || ids(selected) != begin+","+next {
		t.Fatalf("expected one repair per selected transaction, got %s: %v", ids(selected), err)
	}
	request.ids = []string{begin}
	if _, err := request.selectedOf(scan(begin, "--staged")); err == nil {
		t.Fatal("staged selection recovered an unchanged BEGIN")
	}
}

func checkPoolRulePreview(t *testing.T, root, transactions, commit string) {
	t.Helper()
	const rule = "pg-transaction-on-pool"
	for _, sample := range []struct {
		args             []string
		pending, refused string
	}{
		{[]string{"--rule", rule}, transactions, ""},
		{[]string{"--rule", rule, "--staged"}, "", commit},
		{[]string{"--rule", "floating-promise", "--staged"}, "", ""},
	} {
		var output bytes.Buffer
		session := &Session{Cwd: root, Stdout: &output, Stderr: io.Discard}
		code, err := Run(session, append([]string{"--dry-run", "--json"}, sample.args...))
		if err != nil || code != 0 {
			t.Fatalf("%v: exit %d, %v", sample.args, code, err)
		}
		parsed, err := jsv.Parse(output.String())
		report, _ := parsed.(*jsv.Object)
		if err != nil || report == nil || idsIn(report, "pendingReview") != sample.pending ||
			idsIn(report, "notApplied") != sample.refused || idsIn(report, "applied") != "" || idsIn(report, "manual") != "" {
			t.Fatalf("%v: unexpected preview %s", sample.args, output.String())
		}
	}
}

func TestPoolCommitAgainstBaseline(t *testing.T) {
	root := poolProjectBeforeCommit(t, poolTransfer)
	check := func(code int, args ...string) *checkrun.Result {
		t.Helper()
		argv := append([]string{"check", "--only", "rel"}, args...)
		result, err := checkrun.Run(checkrun.Options{Cwd: root, Argv: argv, Getenv: os.Getenv})
		if err != nil {
			t.Fatal(err)
		}
		if result.Code != code {
			t.Fatalf("%v: exit %d, want %d: %s %s", args, result.Code, code, result.Stderr, result.Stdout)
		}
		return result
	}
	report := func(code int, args ...string) *jsv.Object {
		t.Helper()
		result := check(code, append([]string{"--json", "--fail-on", "contract"}, args...)...)
		parsed, err := jsv.Parse(result.Stdout)
		combined, _ := parsed.(*jsv.Object)
		if err != nil || combined == nil || combined.Object("reliability") == nil {
			t.Fatalf("missing reliability report: %s", result.Stdout)
		}
		return combined.Object("reliability")
	}
	initial := check(0, "--write-baseline")
	if !strings.Contains(initial.Stdout+initial.Stderr, "Wrote 1 finding(s)") {
		t.Fatalf("expected BEGIN alone: %s%s", initial.Stdout, initial.Stderr)
	}
	put(t, poolTransfer, root, "transfer.ts")
	gitIn(t, root, "add", "transfer.ts")
	commit := idsIn(report(1, "--staged"), "findings")
	if commit == "" || strings.Contains(commit, ",") {
		t.Fatalf("expected only the staged COMMIT, got %q", commit)
	}
	for _, sample := range []struct {
		args   []string
		hidden float64
	}{
		{[]string{"--baseline"}, 1},
		{[]string{"--baseline", "--staged"}, 0},
	} {
		current := report(1, sample.args...)
		if idsIn(current, "findings") != commit || current.Get("baselineHidden") != sample.hidden ||
			current.Get("contractFindingCount") != float64(1) {
			t.Fatalf("%v: expected COMMIT %s and %v hidden: %s", sample.args, commit, sample.hidden, jsv.MustStringify(current, 0))
		}
	}
	refresh := check(0, "--write-baseline")
	if !strings.Contains(refresh.Stdout+refresh.Stderr, "Wrote 2 finding(s)") {
		t.Fatalf("expected both raw boundaries: %s%s", refresh.Stdout, refresh.Stderr)
	}
	final := report(0, "--baseline", "--staged")
	if idsIn(final, "findings") != "" || final.Get("baselineHidden") != float64(1) || final.Get("contractFindingCount") != float64(0) {
		t.Fatalf("expected only COMMIT to count as hidden: %s", jsv.MustStringify(final, 0))
	}
}
