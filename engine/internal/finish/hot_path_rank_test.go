package finish

import (
	"slices"
	"strconv"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func rankedFinding(rank string) *jsv.Object {
	finding := jsv.NewObject()
	finding.Set("file", "a.ts")
	finding.Set("ruleId", "rule")
	finding.Set("line", float64(1))
	finding.Set("impactLevel", "high")
	if rank != "" {
		hotPath := jsv.NewObject()
		hotPath.Set("rank", rank)
		finding.Set("hotPath", hotPath)
	}
	return finding
}

func TestEqualImpactOrdersByHotPathRank(t *testing.T) {
	findings := []*jsv.Object{rankedFinding("test"), rankedFinding("script"), rankedFinding(""), rankedFinding("background"),
		rankedFinding("request")}
	got := []string{}
	for _, finding := range SortByImpactWithinFiles(findings) {
		rank := ""
		if hotPath := finding.Object("hotPath"); hotPath != nil {
			rank = JSString(hotPath.Get("rank"))
		}
		got = append(got, rank)
	}
	if want := []string{"request", "background", "", "script", "test"}; !slices.Equal(got, want) {
		t.Errorf("order %q", got)
	}
	if HotPathOrder(rankedFinding("unknown")) != HotPathOrder(rankedFinding("")) {
		t.Error("an unknown rank orders like no rank")
	}
}

func TestTheHotPathRankNeverChangesAFindingID(t *testing.T) {
	ranked, plain := []*jsv.Object{rankedFinding("request")}, []*jsv.Object{rankedFinding("")}
	env := testEnv(`C:\repo`)
	env.Sources = memorySources{}
	env.AssignSourceIDs(ranked, env.Cwd)
	env.AssignSourceIDs(plain, env.Cwd)
	if id := JSString(ranked[0].Get("id")); id == "" || id != JSString(plain[0].Get("id")) {
		t.Errorf("ids %q and %q", id, JSString(plain[0].Get("id")))
	}
}

func TestImpactSortIsStableAndKeepsSeparateFileRuns(t *testing.T) {
	first, second := rankedFinding("request"), rankedFinding("request")
	lower := rankedFinding("request")
	lower.Set("impactLevel", "low")
	other := rankedFinding("script")
	other.Set("file", "b.ts")
	last := rankedFinding("test")
	last.Set("impactLevel", "critical")
	original := []*jsv.Object{lower, first, second, other, last}
	input := slices.Clone(original)
	sorted := SortByImpactWithinFiles(input)
	if want := []*jsv.Object{first, second, lower, other, last}; !slices.Equal(sorted, want) {
		t.Fatalf("sorted %v, want %v", sorted, want)
	}
	if !slices.Equal(input, original) {
		t.Fatal("sort reordered the input slice")
	}
}

func BenchmarkSortByImpactWithinFiles(b *testing.B) {
	const findingCount = 2048
	for _, perFile := range []int{1, 4, findingCount} {
		b.Run(strconv.Itoa(perFile)+"-per-file", func(b *testing.B) {
			findings := make([]*jsv.Object, findingCount)
			for index := range findings {
				finding := rankedFinding(hotPathRanks[index%len(hotPathRanks)])
				finding.Set("file", strconv.Itoa(index/perFile)+".ts")
				findings[index] = finding
			}
			b.ReportAllocs()
			for b.Loop() {
				SortByImpactWithinFiles(findings)
			}
		})
	}
}
