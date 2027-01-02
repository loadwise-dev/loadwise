package fix

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

func TestStandalonePoolGroupsOnlySharedRepairs(t *testing.T) {
	const source = poolTransfer + `export async function consecutive(pool: Pool) {
  await pool.query("BEGIN");
  await pool.query("COMMIT");
  await pool.query("BEGIN");
  await pool.query("COMMIT");
}
export async function chained(pool: Pool) {
  await pool.query("BEGIN");
  await pool.query("COMMIT AND CHAIN");
  await pool.query("ROLLBACK AND CHAIN");
  await pool.query("COMMIT");
}
`
	root := poolProjectBeforeCommit(t, source)
	put(t, source, root, "transfer.ts")
	gitIn(t, root, "add", "transfer.ts")
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	type boundary struct {
		RuleID, ID string
		Line       int
		Fix        *struct {
			RequiresReview bool
			Changes        []sitefix.Change
		}
	}
	report := func(extra ...string) map[int]boundary {
		t.Helper()
		args := append([]string{"rel", "--json"}, extra...)
		result, err := checkrun.RunStandalone(checkrun.Options{Cwd: root, PackageRoot: packageRoot, Argv: args})
		if err != nil {
			t.Fatal(err)
		}
		var output struct{ Findings []boundary }
		if err := json.Unmarshal([]byte(result.Stdout), &output); err != nil || result.Code != 1 {
			t.Fatalf("%v: exit %d, decode %v, stderr %s", args, result.Code, err, result.Stderr)
		}
		found := map[int]boundary{}
		for _, finding := range output.Findings {
			if finding.RuleID != "pg-transaction-on-pool" {
				continue
			}
			if _, seen := found[finding.Line]; seen || finding.ID == "" {
				t.Fatalf("%v: duplicate line or missing ID at line %d", args, finding.Line)
			}
			found[finding.Line] = finding
		}
		return found
	}
	all, staged := report(), report("--staged")
	manual := []int{8, 9, 10, 11, 14, 15, 16, 17}
	if len(all) != len(manual)+1 || len(staged) != 1 {
		t.Fatalf("expected one shared repair and %d manual boundaries, got %d full and %d staged", len(manual), len(all), len(staged))
	}
	for _, line := range manual {
		if finding, ok := all[line]; !ok || finding.Fix != nil {
			t.Errorf("expected a manual transaction boundary at line %d", line)
		}
	}
	begin, commit := all[3], staged[5]
	if begin.ID == commit.ID || begin.Fix == nil || commit.Fix == nil || !begin.Fix.RequiresReview ||
		!commit.Fix.RequiresReview || len(begin.Fix.Changes) == 0 || !slices.Equal(begin.Fix.Changes, commit.Fix.Changes) {
		t.Fatal("staging just COMMIT must retain its own ID and the shared review-only edit")
	}
}
