package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

// Both handlers hold the same line, and only the first is proven.
const redirectHandlers = `import express from 'express';
declare function isSafe(url: string): boolean;
const app = express();
app.get('/open', (req, res) => {
  const to = req.query.to;
  res.redirect(to);
});
app.get('/checked', (req, res) => {
  const to = req.query.to; if (!isSafe(to)) return;
  res.redirect(to);
});
`

// A default report takes a finding's ID from the findings beside it, so it needs the unproven one on the same text.
func TestDefaultSecurityScanKeepsPeersAndLeavesTestSourcesOut(t *testing.T) {
	const redirectRule = "open-redirect"
	scanned := func(name string, proofOnly map[string]bool) []string {
		directory := t.TempDir()
		file := filepath.Join(directory, name)
		if err := os.WriteFile(file, []byte(redirectHandlers), 0o644); err != nil {
			t.Fatal(err)
		}
		request := &protocol.Request{
			Version: protocol.Version, CurrentDirectory: directory, Pillars: []string{"security"}, ProofOnlyRules: proofOnly,
			Concurrency: 1, Jobs: []protocol.Job{{Roots: []string{file}, Inputs: []string{file}}},
		}
		found := []string{}
		if err := runRequest(request, newDiskScanFS(), &sharedParses{}, func(reply *protocol.Reply) {
			if reply.Kind != "outcome" {
				return
			}
			for _, group := range reply.Outcome.Groups {
				for _, finding := range group.Findings {
					if finding.RuleID() == redirectRule {
						proven := evidence.Matches(redirectRule, finding.String("confidenceReason"))
						found = append(found, fmt.Sprintf("%d %t", finding.Line(), proven && finding.String("contextualReason") == ""))
					}
				}
			}
		}); err != nil {
			t.Fatal(err)
		}
		return found
	}
	defaultScan := map[string]bool{redirectRule: true}

	for _, scan := range []struct {
		file      string
		proofOnly map[string]bool
		want      []string
	}{
		{"app.ts", nil, []string{"6 true", "10 false"}},
		{"app.ts", defaultScan, []string{"6 true", "10 false"}},
		{"app.test.ts", nil, []string{"6 false", "10 false"}},
		{"app.test.ts", defaultScan, []string{}},
	} {
		if got := scanned(scan.file, scan.proofOnly); !slices.Equal(got, scan.want) {
			t.Errorf("%s, default scan %t: got %v, want %v", scan.file, scan.proofOnly != nil, got, scan.want)
		}
	}
}
