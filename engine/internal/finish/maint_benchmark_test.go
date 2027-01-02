package finish

import (
	"fmt"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func BenchmarkFilterMaintAdvisories(benchmark *testing.B) {
	const files = 100
	const perFile = 100
	ruleIDs := []string{"explicit-any", "dependency-cycle", "deprecated-node-api"}
	for _, hiddenPercent := range []int{0, 50, 90, 100} {
		benchmark.Run(fmt.Sprintf("hidden_%d", hiddenPercent), func(benchmark *testing.B) {
			report := jsv.NewObject()
			entries := make([]*jsv.Object, 0, files*perFile)
			for file := range files {
				path := fmt.Sprintf("src/file_%03d.ts", file)
				for line := range perFile {
					finding := jsv.NewObject()
					finding.Set("file", path)
					finding.Set("line", float64(line+1))
					finding.Set("ruleId", ruleIDs[line%len(ruleIDs)])
					if (line+file)%perFile < hiddenPercent {
						finding.Set("contextualReason", "review")
					}
					entries = append(entries, finding)
				}
			}
			SetFindings(report, entries)
			original := report.Get("findings")
			benchmark.ReportAllocs()
			for benchmark.Loop() {
				report.Set("findings", original)
				FilterMaintAdvisories(report, "", false)
			}
			hidden := len(entries) * hiddenPercent / 100
			if got := len(Findings(report)); got != len(entries)-hidden {
				benchmark.Fatalf("visible = %d, want %d", got, len(entries)-hidden)
			}
			count := report.Get("contextualFindingCount")
			if hidden == 0 && !jsv.IsUndefined(count) || hidden > 0 && count != float64(hidden) {
				benchmark.Fatalf("unexpected contextual finding count %v", count)
			}
		})
	}
}
