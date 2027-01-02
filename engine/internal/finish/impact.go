package finish

import (
	"slices"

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
	return sortByImpactWithinFiles(findings, nil)
}

func sortByImpactWithinFiles(findings []*jsv.Object, omit func(*jsv.Object) bool) []*jsv.Object {
	sorted := make([]*jsv.Object, len(findings))
	copy(sorted, findings)
	kept := sorted[:0]
	for start := 0; start < len(sorted); {
		file := sorted[start].Get("file")
		end := start + 1
		for end < len(sorted) && strictEquals(sorted[end].Get("file"), file) {
			end++
		}
		// A fully hidden file must still separate two runs of the same file.
		run := sorted[start:end]
		if omit != nil {
			run = slices.DeleteFunc(run, omit)
		}
		slices.SortStableFunc(run, func(left, right *jsv.Object) int {
			if difference := ImpactRank(right.Get("impactLevel")) - ImpactRank(left.Get("impactLevel")); difference != 0 {
				return difference
			}
			return HotPathOrder(left) - HotPathOrder(right)
		})
		kept = append(kept, run...)
		start = end
	}
	clear(sorted[len(kept):])
	return kept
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
