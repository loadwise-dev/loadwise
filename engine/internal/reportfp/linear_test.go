package reportfp

import (
	"strings"
	"testing"
	"time"
)

// A quote that never closes must not make every later slash restart the search.
func TestSanitizingALongUnterminatedQuotedPathEnds(t *testing.T) {
	started := time.Now()
	Sanitize(`"` + strings.Repeat("/a", 100_000))
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Errorf("took %s", elapsed)
	}
}
