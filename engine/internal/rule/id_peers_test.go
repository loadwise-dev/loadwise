package rule

import (
	"slices"
	"strings"
	"testing"
)

func TestIDPeersPreserveSelectionOnRepeatedLongLines(t *testing.T) {
	line := strings.Repeat("read();", 8192)
	original := NewFinding("a.ts", 2, 1, "selected", "visible").Set("confidenceReason", "proved")
	other := NewFinding("a.ts", 1, 2, "other", "unrelated")
	context := &Context{Text: line + "\n\t" + line + "  \nread();", findings: []*Finding{original, other}}
	before := NewFinding("a.ts", 1, 1, "selected", "hidden")
	sameLine := NewFinding("a.ts", 2, 8, "selected", "hidden")
	replay := &Context{
		Scan: &Scan{OnlyRules: map[string]bool{"selected": true}},
		findings: []*Finding{
			before,
			NewFinding("a.ts", 1, 2, "other", "unrelated"),
			NewFinding("a.ts", 1, 3, "selected", "different fix").Set("fixSelectionKey", "separate"),
			NewFinding("a.ts", 2, 1, "selected", "visible").Set("confidenceReason", "proved"),
			sameLine,
			NewFinding("a.ts", 3, 1, "selected", "different text"),
		},
	}
	context.addIDPeers(replay)
	if !slices.Equal(context.Findings(), []*Finding{before, original, sameLine, other}) {
		t.Fatalf("expected only the original objects and their two hidden peers, got %d findings", len(context.Findings()))
	}
}
