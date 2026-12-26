package plan

import (
	"os"
	"path/filepath"
	"testing"
)

// BenchmarkPlanTwenty plans the default check of the Twenty corpus repo; set LOADWISE_PLAN_CORPUS_DIR.
func BenchmarkPlanTwenty(b *testing.B) {
	corpus := os.Getenv("LOADWISE_PLAN_CORPUS_DIR")
	if corpus == "" {
		b.Skip("set LOADWISE_PLAN_CORPUS_DIR to the corpus folder")
	}
	cwd := filepath.Join(corpus, "twenty")
	for b.Loop() {
		plan, err := Build(cwd, []string{"check", "--json"}, emptyEnvironment)
		if err != nil {
			b.Fatal(err)
		}
		b.Log(plan.Timings)
	}
}
