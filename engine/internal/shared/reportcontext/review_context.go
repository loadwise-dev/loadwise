package reportcontext

import (
	"strings"
)

// This file is lib/performance/analysis/review-context.ts.

const reviewMarker = "loadwise-reviewed"

// loopRules are the per-item loop rules whose loops can be one-at-a-time on purpose; see loopReviewReason.
var loopRules = setOf(
	"orm-query-in-loop",
	"service-query-in-loop",
	"typeorm-transaction-in-loop",
	"orm-transaction-in-loop",
	"queue-add-in-loop",
)

func setOf(values ...string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		set[value] = true
	}
	return set
}

// HasReviewMarkers is `reviewMarkers.some((marker) => text.includes(marker))` of review-context.ts.
func HasReviewMarkers(text string) bool {
	return strings.Contains(text, reviewMarker)
}
