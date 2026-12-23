package reportcontext

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

const reviewMarker = "loadwise-reviewed"

// HasReviewMarkers reports whether text contains any review marker.
func HasReviewMarkers(text string) bool {
	return strings.Contains(text, reviewMarker)
}

var protectedRules = jskit.SetOf(
	"pg-transaction-on-pool",
	"prisma-scope-unverified",
	"drizzle-scope-unverified",
	"prisma-transaction-client-escape",
	"typeorm-transaction-client-escape",
	"orm-transaction-client-escape",
	"prisma-read-modify-write",
)

// ReviewProtected reports whether a source rule rejects review comments and editor dismissals.
func ReviewProtected(ruleID string) bool { return protectedRules[ruleID] }
