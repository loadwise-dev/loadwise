package reportcontext

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// This file is lib/performance/analysis/review-context.ts.

const reviewMarker = "loadwise-reviewed"

// loopRules are the per-item loop rules whose loops can be one-at-a-time on purpose; see loopReviewReason.
var loopRules = jskit.SetOf(
	"orm-query-in-loop",
	"service-query-in-loop",
	"typeorm-transaction-in-loop",
	"orm-transaction-in-loop",
	"queue-add-in-loop",
)

// HasReviewMarkers is `reviewMarkers.some((marker) => text.includes(marker))` of review-context.ts.
func HasReviewMarkers(text string) bool {
	return strings.Contains(text, reviewMarker)
}
