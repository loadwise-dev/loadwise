package reportcontext

import (
	"strings"
)

const reviewMarker = "loadwise-reviewed"

// HasReviewMarkers reports whether text contains any review marker.
func HasReviewMarkers(text string) bool {
	return strings.Contains(text, reviewMarker)
}
