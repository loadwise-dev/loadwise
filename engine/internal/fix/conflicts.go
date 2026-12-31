package fix

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// changeRange is a change with the lines it takes in its file.
type changeRange struct {
	file, key   string
	first, last int
	change      edit.Change
	owner       *Candidate
}

func (r *run) changeRanges(candidate *Candidate) ([]changeRange, error) {
	var ranges []changeRange
	for _, change := range candidate.Changes {
		if change.Create {
			continue
		}
		file, err := r.targetKey(change.File)
		if err != nil {
			return nil, err
		}
		matching := matchingChange(change)
		first, last := HunkRange(matching)
		ranges = append(ranges, changeRange{file, changeKey(file, matching), first, last, matching, candidate})
	}
	return ranges, nil
}

func (r *run) rangesConflict(first, second *changeRange) (bool, error) {
	if first.first > second.last || second.first > first.last || first.key == second.key {
		return false, nil
	}
	pure, err := r.isPureImportChange(first.change)
	if err != nil || !pure {
		return true, err
	}
	pure, err = r.isPureImportChange(second.change)
	return !pure, err
}

// splitCreateConflicts leaves one owner for each file that a fix of the run creates.
func (r *run) splitCreateConflicts(candidates []*Candidate) (split, error) {
	type creator struct {
		candidate *Candidate
		key       string
	}
	var result split
	creators := map[string]creator{}
	for _, candidate := range candidates {
		for _, change := range candidate.Changes {
			if !change.Create {
				continue
			}
			file, err := r.targetKey(change.File)
			if err != nil {
				return result, err
			}
			if _, taken := creators[file]; !taken {
				creators[file] = creator{candidate, changeKey(file, change)}
			}
		}
	}
	for _, candidate := range candidates {
		reason := ""
		for _, change := range candidate.Changes {
			file, err := r.targetKey(change.File)
			if err != nil {
				return result, err
			}
			owner, created := creators[file]
			if created && owner.candidate != candidate && changeKey(file, change) != owner.key {
				reason = fmt.Sprintf("#%s creates %s in this run; run the fix again after it", owner.candidate.ID(), change.File)
				break
			}
		}
		if reason == "" {
			result.kept = append(result.kept, candidate)
		} else {
			result.refused = append(result.refused, refusedCandidate{candidate, reason})
		}
	}
	return result, nil
}

func carriesEarlierEdit(outer, inner *changeRange) bool {
	if outer.first > inner.first || outer.last < inner.last {
		return false
	}
	before, after := jskit.SplitLines(outer.change.Before), jskit.SplitLines(outer.change.After)
	if len(after) <= len(before) {
		return false
	}
	relative := inner.change
	relative.Line = inner.first - outer.first + 1
	_, carried := relocateChange(relative, &appliedEdits{before, after,
		[]edit.AppliedHunk{{Key: outer.key, Removed: len(before), Added: len(after)}}})
	return carried
}

// wrapperPriority is the height of a change that wraps every earlier edit it overlaps, or 0.
func (r *run) wrapperPriority(ranges []changeRange, earlier map[string][]changeRange) (int, error) {
	if !slices.ContainsFunc(ranges, func(taken changeRange) bool {
		return lineCount(taken.change.After) > taken.last-taken.first+1
	}) {
		return 0, nil
	}
	widest := 0
	for index := range ranges {
		taken := &ranges[index]
		for previous := range earlier[taken.file] {
			conflicts, err := r.rangesConflict(taken, &earlier[taken.file][previous])
			if err != nil {
				return 0, err
			}
			if !conflicts {
				continue
			}
			if !carriesEarlierEdit(taken, &earlier[taken.file][previous]) {
				return 0, nil
			}
			widest = max(widest, taken.last-taken.first+1)
		}
	}
	return widest, nil
}

// claim is a candidate in the order it may take its lines.
type claim struct {
	candidate *Candidate
	ranges    []changeRange
	priority  int
}

// claimOrder keeps scan order for conflicts, unless a wrapper can carry every earlier edit it overlaps. The wrapper then
// runs first, so its preserved lines can be found again for the next pass.
func (r *run) claimOrder(candidates []*Candidate) ([]claim, error) {
	// Every pair of overlapping changes is asked whether both only add imports: parse them all at once.
	var matching []edit.Change
	for _, candidate := range candidates {
		for _, change := range candidate.Changes {
			matching = append(matching, matchingChange(change))
		}
	}
	r.parseImports(matching)
	order := make([]claim, 0, len(candidates))
	earlier := map[string][]changeRange{}
	for _, candidate := range candidates {
		ranges, err := r.changeRanges(candidate)
		if err != nil {
			return nil, err
		}
		priority, err := r.wrapperPriority(ranges, earlier)
		if err != nil {
			return nil, err
		}
		for _, taken := range ranges {
			earlier[taken.file] = append(earlier[taken.file], taken)
		}
		order = append(order, claim{candidate, ranges, priority})
	}
	slices.SortStableFunc(order, func(left, right claim) int { return cmp.Compare(right.priority, left.priority) })
	return order, nil
}

func (r *run) splitOverlapConflicts(candidates []*Candidate) (split, error) {
	order, err := r.claimOrder(candidates)
	if err != nil {
		return split{}, err
	}
	var result split
	claimed := map[string][]changeRange{}
	refused := map[*Candidate]bool{}
	for _, next := range order {
		reason, err := r.claimedReason(next.ranges, claimed)
		if err != nil {
			return split{}, err
		}
		if reason != "" {
			refused[next.candidate] = true
			result.refused = append(result.refused, refusedCandidate{next.candidate, reason})
			continue
		}
		for _, taken := range next.ranges {
			claimed[taken.file] = append(claimed[taken.file], taken)
		}
	}
	result.kept = without(candidates, refused)
	return result, nil
}

func (r *run) claimedReason(ranges []changeRange, claimed map[string][]changeRange) (string, error) {
	for index := range ranges {
		wanted := &ranges[index]
		for owner := range claimed[wanted.file] {
			conflicts, err := r.rangesConflict(&claimed[wanted.file][owner], wanted)
			if err != nil {
				return "", err
			}
			if conflicts {
				return fmt.Sprintf("#%s changes %s:%d in this run; run the fix again after it",
					claimed[wanted.file][owner].owner.ID(), wanted.change.File, wanted.first), nil
			}
		}
	}
	return "", nil
}

func without(candidates []*Candidate, left map[*Candidate]bool) []*Candidate {
	var kept []*Candidate
	for _, candidate := range candidates {
		if !left[candidate] {
			kept = append(kept, candidate)
		}
	}
	return kept
}
