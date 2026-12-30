package reportcontext

import (
	"fmt"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
)

func IsLoopRule(ruleID string) bool {
	// Only model database round trips. Concurrent HTTP requests still make N trips,
	// and service helpers can skip items or run multiple operations.
	return strings.HasSuffix(ruleID, "-query-in-loop") && ruleID != "service-query-in-loop"
}

// LoopImpact returns the loop impact of the current snapshot.
func LoopImpact(context *rule.Context) any {
	const illustrativeItems = 1000
	snapshot := schema.CurrentSnapshot(context.Scan)
	if snapshot != nil && snapshot.RoundTrip != nil {
		probe := "SELECT 1"
		if snapshot.Dialect == "mongo" {
			probe = "ping"
		}
		capturedOn := ""
		if snapshot.CapturedAt != "" {
			const dateLength = len("2006-01-02")
			capturedOn = " on " + snapshot.CapturedAt[:min(len(snapshot.CapturedAt), dateLength)]
		}
		trip := snapshot.RoundTrip
		method := fmt.Sprintf("round trip measured (median of %d %s from the CLI host%s) x 1,000 illustrative items; excludes query execution", trip.Runs, probe, capturedOn)
		return rule.NewObject().Set("kind", "estimated").Set("measured", []string{"after"}).
			Set("before", illustrativeItems*trip.MedianMs).Set("after", trip.MedianMs).Set("unit", "ms").Set("method", method)
	}
	return rule.NewObject().
		Set("kind", "estimated").
		Set("before", "N").
		Set("after", 1).
		Set("unit", "round trips").
		Set("method", "query count model")
}
