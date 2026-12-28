package finish

import (
	"sort"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

var hotPathRanks = []string{"request", "background", "unknown", "script", "test"}

const unknownHotPathOrder = 2

// ImpactRank is impactRank: the level's index in low, medium, high, critical; -1 for anything else.
func ImpactRank(level jsv.Value) int {
	for index, candidate := range rules().ImpactLevels {
		if level == candidate {
			return index
		}
	}
	return -1
}

// ImpactByRule is a checker's rulesByPillar impact table, by report name.
func ImpactByRule(pillar string) map[string]string { return rules().Pillars[pillar].ImpactByRule }

// AnnotateImpact is annotateImpact: `finding.impactLevel = impactByRule[finding.ruleId] ?? finding.impactLevel`. The
// assignment always happens, so a finding without either gets an undefined impactLevel key in that position.
func AnnotateImpact(findings []*jsv.Object, impactByRule map[string]string) []*jsv.Object {
	for _, finding := range findings {
		if level, ok := impactByRule[finding.Str("ruleId")]; ok {
			finding.Set("impactLevel", level)
		} else {
			finding.Set("impactLevel", finding.Get("impactLevel"))
		}
	}
	return findings
}

// FilterMinImpact is filterMinImpact; minImpact "" stands for undefined.
func FilterMinImpact(findings []*jsv.Object, minImpact string) []*jsv.Object {
	if minImpact == "" {
		return findings
	}
	floor := ImpactRank(minImpact)
	kept := []*jsv.Object{}
	for _, finding := range findings {
		if ImpactRank(finding.Get("impactLevel")) >= floor {
			kept = append(kept, finding)
		}
	}
	return kept
}

// HotPathOrder is hotPathOrder: request before job before script before test, unknown in the middle.
func HotPathOrder(finding *jsv.Object) int {
	rank := jsv.Value("")
	if hotPath := finding.Object("hotPath"); hotPath != nil {
		if value := hotPath.Get("rank"); value != nil && !jsv.IsUndefined(value) {
			rank = value
		}
	}
	for index, candidate := range hotPathRanks {
		if rank == candidate {
			return index
		}
	}
	return unknownHotPathOrder
}

// SortByImpactWithinFiles is sortByImpactWithinFiles: most severe first within each run of findings from one file,
// then the hottest code; equal ranks and the files keep their order.
func SortByImpactWithinFiles(findings []*jsv.Object) []*jsv.Object {
	sorted := make([]*jsv.Object, 0, len(findings))
	for start := 0; start < len(findings); {
		end := start
		for end < len(findings) && strictEquals(findings[end].Get("file"), findings[start].Get("file")) {
			end++
		}
		run := append([]*jsv.Object(nil), findings[start:end]...)
		sort.SliceStable(run, func(i, j int) bool {
			left, right := run[i], run[j]
			if difference := ImpactRank(right.Get("impactLevel")) - ImpactRank(left.Get("impactLevel")); difference != 0 {
				return difference < 0
			}
			return HotPathOrder(left) < HotPathOrder(right)
		})
		sorted = append(sorted, run...)
		start = end
	}
	return sorted
}

// strictEquals is === for the primitive values finding fields hold; objects compare by identity.
func strictEquals(left, right jsv.Value) bool {
	switch typed := left.(type) {
	case float64:
		number, ok := right.(float64)
		return ok && typed == number
	case string, bool, nil:
		return left == right
	case *jsv.Object:
		object, ok := right.(*jsv.Object)
		return ok && typed == object
	}
	return jsv.IsUndefined(left) && jsv.IsUndefined(right)
}
