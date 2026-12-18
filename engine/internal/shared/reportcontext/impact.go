package reportcontext

import (
	"strings"

	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

// IsLoopRule is isLoopRule of lib/performance/cli/impact.ts.
func IsLoopRule(ruleID string) bool {
	// Service helpers can skip items or run multiple operations, so neither trip count is known.
	return (strings.HasSuffix(ruleID, "-query-in-loop") && ruleID != "service-query-in-loop") ||
		ruleID == "sequential-http-in-loop"
}

// LoopImpact is loopImpact(currentSnapshot()) of lib/performance/cli/impact.ts.
// TODO(H-perf-schema): the schema snapshot is not available in Go yet. With a measured round trip the TypeScript
// returns a millisecond impact (`measured: ['after']`, the median times 1,000 illustrative items); this returns the
// result for no snapshot, which is what a scan without a database snapshot gets.
func LoopImpact(context *rule.Context) any {
	return rule.NewObject().
		Set("kind", "estimated").
		Set("before", "N").
		Set("after", 1).
		Set("unit", "round trips").
		Set("method", "query count model")
}
