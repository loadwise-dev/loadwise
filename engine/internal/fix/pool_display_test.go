package fix

import (
	"strings"
	"testing"
)

func TestNamedPoolBoundariesShowOneDiffAndBothOutcomes(t *testing.T) {
	const before = "pool.query('BEGIN');\npool.query('COMMIT');"
	const after = "client.query('BEGIN');\nclient.query('COMMIT');"
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			root := project(t, map[string]string{"package.json": "{}", "transfer.ts": before + "\n"})
			change := replace("transfer.ts", 1, before, after)
			findings := inFiles("transfer.ts", fixOf("begin", change), fixOf("commit", change))
			for _, finding := range findings {
				finding.Set("ruleId", "pg-transaction-on-pool")
				marked(finding, "requiresReview")
				finding.Object("fix").Set("note", "Review boundary "+finding.Str("id"))
			}
			options := `"no-format":true,"only":["begin","commit"]`
			if format == "json" {
				options = named("begin,commit")
			}
			code, stdout, err := checkerCase{checker: "rel", options: options}.run(t, root, findings...)
			if err != nil || code != 0 || textOf(t, root, "transfer.ts") != after+"\n" {
				t.Fatalf("exit %d: %v\n%s", code, err, stdout)
			}
			if format == "json" {
				if got := outcomes(t, stdout); got != "applied begin; alreadyApplied commit; failed " {
					t.Fatal(got)
				}
				return
			}
			for _, fragment := range []string{"#begin]", "#commit]", "message of begin", "message of commit",
				"Review boundary begin", "Review boundary commit", "client.query('BEGIN')", "client.query('COMMIT')", alreadyEarlier} {
				if strings.Count(stdout, fragment) != 1 {
					t.Fatalf("expected %q once in %s", fragment, stdout)
				}
			}
		})
	}
}
