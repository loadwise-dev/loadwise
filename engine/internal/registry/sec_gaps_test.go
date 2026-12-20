//go:build !lwonly

package registry

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// Every name of the security order table has a registered entry, so no check of lib/security/analyze.ts is silently
// skipped by a Go scan.
func TestSecurityOrderHasNoGaps(t *testing.T) {
	for _, gap := range rule.Gaps() {
		if strings.HasPrefix(string(gap.Hook), "sec.") {
			t.Errorf("%s has no registered entry for %s", gap.Hook, gap.Name)
		}
	}
}

func TestSecurityAnalyzerIsLinked(t *testing.T) {
	if !sec.Linked() {
		t.Error("the security analyzer lacks the file context of H-sec-core or the security context of O-sec-exposure")
	}
}
