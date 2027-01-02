package lwconfig

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	ruleproof "github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestProofOnlyRespectsFullReportsAndOverrides(t *testing.T) {
	root := t.TempDir()
	getenv := func(string) string { return "" }
	check := func(args ...string) map[string]bool {
		t.Helper()
		options, err := ParseCheckArgs(args, root, getenv)
		if err != nil {
			t.Fatal(err)
		}
		return ProofOnlyRules(options, getenv)
	}
	const id = "floating-promise"
	if !check("--json")[id] || len(check("--json", "--include-contextual")) != 0 {
		t.Fatal("proof gating must be limited to default reports")
	}
	config := filepath.Join(root, "loadwise.config.json")
	for _, settings := range []string{
		`{"showUnprovenRules":true}`,
		`{"rules":{"floating-promise":"warn"}}`,
		`{"overrides":[{"files":["src/**"],"rules":{"floating-promise":"error"}}]}`,
	} {
		if err := os.WriteFile(config, []byte(settings), 0o600); err != nil {
			t.Fatal(err)
		}
		if check("--json")[id] {
			t.Errorf("explicitly requested findings would be lost under %s", settings)
		}
	}
}

func TestDefaultCheckRunsHiddenRulesWithConfirmedFindings(t *testing.T) {
	options, err := ParseCheckArgs([]string{"--json"}, t.TempDir(), func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	getenv := func(string) string { return "" }
	skipped := SkipRules(options.Settings, options, getenv)
	proofOnly := ProofOnlyRules(options, getenv)
	for ruleID := range ruleproof.ShownWhenConfirmed {
		if !isRuleHiddenByDefault(ruleID) || slices.Contains(skipped, ruleID) {
			t.Errorf("%s must be hidden by default and still run", ruleID)
		}
		if !proofOnly[ruleID] {
			t.Errorf("%s must require proof in default reports", ruleID)
		}
	}
	const unproven = "array-shift-in-fifo-drain"
	if !slices.Contains(skipped, unproven) || proofOnly[unproven] {
		t.Errorf("%s must stay skipped without a per-finding confirmation path", unproven)
	}
}
