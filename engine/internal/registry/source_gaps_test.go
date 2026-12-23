//go:build !lwonly

package registry

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// Verify checks registrations against the tables. The reverse direction
// catches a missing package import that would otherwise skip a detector.
func TestSourceAnalyzerOrderHasNoGaps(t *testing.T) {
	for _, gap := range rule.Gaps() {
		pillar, _, _ := strings.Cut(string(gap.Hook), ".")
		switch pillar {
		case "perf", "rel", "a11y":
			t.Errorf("%s has no registered entry for %s", gap.Hook, gap.Name)
		}
	}
}
