package analysismodule

import (
	"slices"
	"strings"
	"testing"
)

func TestUnreadableSourceKeepsOtherFiles(t *testing.T) {
	paths := []string{"src/main.ts", "src/missing.ts", "src/used.ts"}
	for _, workers := range []int{1, 2} {
		for _, changed := range [][]string{nil, paths} {
			result := scanOneBroken(t, workers, ScanHost{Inventory: paths, InventorySkippedLink: new(bool), ChangedFiles: changed})
			if len(result.SkippedFiles) != 1 || result.SkippedFiles[0].File != paths[1] || !strings.Contains(result.SkippedFiles[0].Reason, "Could not read source") || len(result.Defects) != 0 {
				t.Fatalf("skipped %v, faults %v", result.SkippedFiles, result.Defects)
			}
			if len(result.Findings) == 0 || !slices.Contains(result.SkippedRules, "unreferenced-file") {
				t.Fatalf("findings %d, skipped rules %v", len(result.Findings), result.SkippedRules)
			}
			for _, finding := range result.Findings {
				if finding.RuleID() == "unreferenced-file" || finding.RuleID() == "unused-export" {
					t.Errorf("reported %s despite unreadable imports", finding.RuleID())
				}
			}
		}
	}
}
