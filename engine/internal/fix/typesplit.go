package fix

// The type check refuses a file as a whole; this finds the fixes that cause the errors, so the others in the file can
// still be applied.

import (
	"fmt"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// maxSplitChecks: halving finds a bad fix in a few checks, but a file where nearly every fix is bad needs up to two
// checks per fix.
const maxSplitChecks = 64

// refusedCandidate is a fix that is not applied, and why.
type refusedCandidate struct {
	candidate *Candidate
	reason    string
}

type split struct {
	kept    []*Candidate
	refused []refusedCandidate
}

// typeSplitter asks the questions of a split.
type typeSplitter struct {
	// filesOf are the keys of the files a fix edits.
	filesOf func(*Candidate) []string
	// check says by file key why the fixes together are refused. It is nil when no file they edit can be blamed: the
	// error is in a file none of them edits, or they cannot be staged without the others.
	check func([]*Candidate) (*jskit.Map[string, string], error)
}

// fileGroup holds fixes connected by the files they edit.
type fileGroup struct {
	files   []string
	members []*Candidate
	// waiting are the parts still to be checked, in order.
	waiting [][]*Candidate
}

func firstReason(files []string, reasons *jskit.Map[string, string]) (string, bool) {
	for _, file := range files {
		if reason, found := reasons.Get(file); found {
			return reason, true
		}
	}
	return "", false
}

func (s typeSplitter) groupsSharingFiles(candidates []*Candidate) []*fileGroup {
	var groups []*fileGroup
	for _, candidate := range candidates {
		files := s.filesOf(candidate)
		merged := &fileGroup{}
		var apart []*fileGroup
		for _, group := range groups {
			if slices.ContainsFunc(files, func(file string) bool { return slices.Contains(group.files, file) }) {
				merged.files = append(merged.files, group.files...)
				merged.members = append(merged.members, group.members...)
			} else {
				apart = append(apart, group)
			}
		}
		for _, file := range files {
			if !slices.Contains(merged.files, file) {
				merged.files = append(merged.files, file)
			}
		}
		merged.members = append(merged.members, candidate)
		groups = append(apart, merged)
	}
	return groups
}

// halves are both halves of the list, or the list itself when it has a single item.
func halves(items []*Candidate) [][]*Candidate {
	if len(items) == 0 {
		return nil
	}
	middle := (len(items) + 1) / 2
	if middle == len(items) {
		return [][]*Candidate{items}
	}
	return [][]*Candidate{items[:middle:middle], items[middle:]}
}

// separatingParts splits the list in two once for each bit of the item index. Any two items differ in some bit, so for
// each of them there is a part that holds it without the other.
func separatingParts(items [][]*Candidate) [][]*Candidate {
	var parts [][]*Candidate
	for bit := 1; bit == 1 || bit < len(items); bit *= 2 {
		var set, unset []*Candidate
		for index, item := range items {
			if index&bit != 0 {
				set = append(set, item...)
			} else {
				unset = append(unset, item...)
			}
		}
		parts = append(parts, set, unset)
	}
	return parts
}

// eachCausesAnError: files are checked together, so a refused fix may have the error of a fix in another refused file.
// Apart from that fix its own file is clean, or the error shows in a file that no fix of the part edits.
func (s typeSplitter) eachCausesAnError(part []*Candidate, reasons *jskit.Map[string, string]) bool {
	if reasons == nil {
		return false
	}
	edited := map[string]bool{}
	for _, candidate := range part {
		for _, file := range s.filesOf(candidate) {
			edited[file] = true
		}
	}
	if slices.ContainsFunc(reasons.Keys(), func(file string) bool { return !edited[file] }) {
		return false
	}
	return !slices.ContainsFunc(part, func(candidate *Candidate) bool {
		_, blamed := firstReason(s.filesOf(candidate), reasons)
		return !blamed
	})
}

// splitRun is one split under way.
type splitRun struct {
	typeSplitter
	candidates []*Candidate
	accepted   map[*Candidate]bool
	refused    []refusedCandidate
	groups     []*fileGroup
	checks     int
}

func (s *splitRun) checkWithAccepted(part []*Candidate) (*jskit.Map[string, string], error) {
	trial := make([]*Candidate, 0, len(s.accepted)+len(part))
	for _, candidate := range s.candidates {
		if s.accepted[candidate] || slices.Contains(part, candidate) {
			trial = append(trial, candidate)
		}
	}
	return s.check(trial)
}

func (s *splitRun) settle(group *fileGroup, reasons *jskit.Map[string, string]) {
	part := group.waiting[0]
	group.waiting = group.waiting[1:]
	reason, blamed := firstReason(group.files, reasons)
	switch {
	case !blamed:
		for _, candidate := range part {
			s.accepted[candidate] = true
		}
	case len(part) == 1:
		s.refused = append(s.refused, refusedCandidate{part[0], reason})
	default:
		group.waiting = append(halves(part), group.waiting...)
	}
}

// checkParts checks one part of every refused file at a time, so many files cost about as many checks as the one with
// the most fixes. It is false when an error may not be caused by a fix in the file that has it.
func (s *splitRun) checkParts() (bool, error) {
	for ; s.checks < maxSplitChecks; s.checks++ {
		var active []*fileGroup
		var parts []*Candidate
		for _, group := range s.groups {
			if len(group.waiting) > 0 {
				active = append(active, group)
				parts = append(parts, group.waiting[0]...)
			}
		}
		if len(active) == 0 {
			return true, nil
		}
		reasons, err := s.checkWithAccepted(parts)
		if err != nil || reasons == nil {
			return false, err
		}
		for _, file := range reasons.Keys() {
			if !slices.ContainsFunc(active, func(group *fileGroup) bool { return slices.Contains(group.files, file) }) {
				return false, nil
			}
		}
		for _, group := range active {
			s.settle(group, reasons)
		}
	}
	return true, nil
}

// confirmAcrossGroups repeats the check where fixes of different groups may have been blamed for each other.
func (s *splitRun) confirmAcrossGroups(groups []*fileGroup) (bool, error) {
	// Two fixes accepted in the same round can still fail together, and later fixes were then blamed for their error.
	if s.checks < maxSplitChecks {
		reasons, err := s.checkWithAccepted(nil)
		if err != nil || reasons == nil || reasons.Len() > 0 {
			return false, err
		}
	}
	// The parts divide whole groups, so a fix that causes an error in the files of another group is checked without the
	// fixes of that group, which could have the same error themselves.
	refused := map[*Candidate]bool{}
	for _, entry := range s.refused {
		refused[entry.candidate] = true
	}
	refusedGroups := make([][]*Candidate, len(groups))
	for index, group := range groups {
		for _, candidate := range group.members {
			if refused[candidate] {
				refusedGroups[index] = append(refusedGroups[index], candidate)
			}
		}
	}
	parts := separatingParts(refusedGroups)
	for _, part := range parts[:min(len(parts), maxSplitChecks-s.checks)] {
		reasons, err := s.checkWithAccepted(part)
		if err != nil || !s.eachCausesAnError(part, reasons) {
			return false, err
		}
	}
	return true, nil
}

// splitByTypeErrors finds the fixes that cause the errors of refusals. It is nil when an error may not be caused by a
// fix in the file that has it.
func (s typeSplitter) splitByTypeErrors(candidates []*Candidate, refusals *jskit.Map[string, string]) (*split, error) {
	work := &splitRun{typeSplitter: s, candidates: candidates, accepted: map[*Candidate]bool{}}
	var blocked []*Candidate
	for _, candidate := range candidates {
		if _, blamed := firstReason(s.filesOf(candidate), refusals); blamed {
			blocked = append(blocked, candidate)
		} else {
			work.accepted[candidate] = true
		}
	}
	// With no fix left in the refused files, a remaining error comes from an edit to another file.
	if len(work.accepted) > 0 {
		reasons, err := work.checkWithAccepted(nil)
		if err != nil || reasons == nil || reasons.Len() > 0 {
			return nil, err
		}
	}
	groups := s.groupsSharingFiles(blocked)
	for _, group := range groups {
		if reason, blamed := firstReason(group.files, refusals); blamed && len(group.members) == 1 {
			work.refused = append(work.refused, refusedCandidate{group.members[0], reason})
			continue
		}
		group.waiting = halves(group.members)
		work.groups = append(work.groups, group)
	}
	if sound, err := work.checkParts(); err != nil || !sound {
		return nil, err
	}
	if len(groups) > 1 {
		if sound, err := work.confirmAcrossGroups(groups); err != nil || !sound {
			return nil, err
		}
	}
	for _, group := range work.groups {
		for _, part := range group.waiting {
			for _, candidate := range part {
				work.refused = append(work.refused, refusedCandidate{candidate, fmt.Sprintf(
					"%s: this fix was not checked on its own, because the type check stopped after %d tries to find the fixes that introduce type errors; select it by its id to check it alone",
					candidate.Changes[0].File, maxSplitChecks)})
			}
		}
	}
	if len(work.refused) == 0 {
		return nil, nil
	}
	result := &split{refused: work.refused}
	for _, candidate := range candidates {
		if work.accepted[candidate] {
			result.kept = append(result.kept, candidate)
		}
	}
	return result, nil
}
