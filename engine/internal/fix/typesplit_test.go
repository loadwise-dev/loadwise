package fix

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

func candidateIn(id string, files ...string) *Candidate {
	changes := make([]edit.Change, len(files))
	for index, file := range files {
		changes[index] = replace(file, 1, "old", id)
	}
	return CandidateOf(fixOf(id, changes...))
}

func filesOfCandidate(candidate *Candidate) []string {
	files := make([]string, len(candidate.Changes))
	for index, change := range candidate.Changes {
		files[index] = change.File
	}
	return files
}

func candidateIDs(candidates []*Candidate) []string {
	findings := make([]*jsv.Object, len(candidates))
	for index, candidate := range candidates {
		findings[index] = candidate.Finding
	}
	return strings.FieldsFunc(ids(findings), func(separator rune) bool { return separator == ',' })
}

// typeCheck stands in for the type check: it answers with the error of each file from the ids of the staged fixes.
// A nil map means that no file of the fixes can be blamed.
type typeCheck func(present []string) map[string]string

// splitWith splits the candidates by the errors of the check, and counts how often it was asked.
func splitWith(t *testing.T, candidates []*Candidate, answer typeCheck) (result *split, checks int) {
	t.Helper()
	check := func(trial []*Candidate) (*jskit.Map[string, string], error) {
		checks++
		found := answer(candidateIDs(trial))
		if found == nil {
			return nil, nil
		}
		reasons := jskit.NewMap[string, string]()
		for _, file := range slices.Sorted(maps.Keys(found)) {
			reasons.Set(file, found[file])
		}
		return reasons, nil
	}
	refusals, err := check(candidates)
	if err != nil {
		t.Fatal(err)
	}
	checks = 0
	result, err = typeSplitter{filesOfCandidate, check}.splitByTypeErrors(candidates, refusals)
	if err != nil {
		t.Fatal(err)
	}
	return result, checks
}

// badFixes makes a check that refuses every file a bad fix edits, with the error of the first one.
func badFixes(candidates []*Candidate, isBad func(id string) bool) typeCheck {
	return func(present []string) map[string]string {
		reasons := map[string]string{}
		for _, candidate := range candidates {
			id := candidate.Finding.Str("id")
			if !isBad(id) || !slices.Contains(present, id) {
				continue
			}
			for _, file := range filesOfCandidate(candidate) {
				if _, known := reasons[file]; !known {
					reasons[file] = "error of " + id
				}
			}
		}
		return reasons
	}
}

func refusedBy(result *split) []string {
	names := make([]string, len(result.refused))
	for index, refused := range result.refused {
		names[index] = refused.candidate.Finding.Str("id")
	}
	return names
}

func TestSplitFindsBadFixesInFewChecks(t *testing.T) {
	numbered := func(count int) []*Candidate {
		candidates := make([]*Candidate, count)
		for index := range candidates {
			candidates[index] = candidateIn(strconv.Itoa(index), "many.ts")
		}
		return candidates
	}
	var pairs []*Candidate
	for file := range 50 {
		name := fmt.Sprintf("%d.ts", file)
		pairs = append(pairs, candidateIn(fmt.Sprintf("good-%d", file), name), candidateIn(fmt.Sprintf("bad-%d", file), name))
	}
	for name, sample := range map[string]struct {
		candidates []*Candidate
		isBad      func(id string) bool
		checks     int
	}{
		"one among many in a file":          {numbered(128), func(id string) bool { return id == "77" }, 14},
		"one in each of many files":         {pairs, func(id string) bool { return strings.HasPrefix(id, "bad") }, 16},
		"a fix of two files between others": {[]*Candidate{candidateIn("left", "left.ts"), candidateIn("both", "left.ts", "right.ts"), candidateIn("right", "right.ts")}, func(id string) bool { return id == "both" }, 14},
	} {
		t.Run(name, func(t *testing.T) {
			result, checks := splitWith(t, sample.candidates, badFixes(sample.candidates, sample.isBad))
			if result == nil || checks > sample.checks {
				t.Fatalf("%v after %d checks", result, checks)
			}
			good := slices.DeleteFunc(candidateIDs(sample.candidates), sample.isBad)
			if kept := candidateIDs(result.kept); !slices.Equal(kept, good) {
				t.Errorf("kept %q", kept)
			}
			for _, refused := range result.refused {
				if id := refused.candidate.Finding.Str("id"); !sample.isBad(id) || refused.reason != "error of "+id {
					t.Errorf("refused %s: %s", id, refused.reason)
				}
			}
		})
	}

	allBad := numbered(200)
	result, checks := splitWith(t, allBad, badFixes(allBad, func(string) bool { return true }))
	if result == nil || len(result.kept) != 0 || len(result.refused) != len(allBad) || checks > maxSplitChecks {
		t.Fatalf("%v after %d checks", result, checks)
	}
	// Another run would check the same fixes in the same order and stop at the same place.
	if last := result.refused[len(allBad)-1].reason; !strings.Contains(last, "not checked on its own") || strings.Contains(last, "run the fix again") {
		t.Error(last)
	}
}

func TestSplitKeepsTheFirstOfTwoFixesThatFailTogether(t *testing.T) {
	var candidates []*Candidate
	for _, id := range []string{"one", "left", "three", "right"} {
		candidates = append(candidates, candidateIn(id, "pair.ts"))
	}
	result, _ := splitWith(t, candidates, func(present []string) map[string]string {
		if slices.Contains(present, "left") && slices.Contains(present, "right") {
			return map[string]string{"pair.ts": "type error"}
		}
		return map[string]string{}
	})
	if result == nil || !slices.Equal(candidateIDs(result.kept), []string{"one", "left", "three"}) || !slices.Equal(refusedBy(result), []string{"right"}) {
		t.Errorf("%+v", result)
	}
}

// A file is checked with the edits of others, so its error can belong to a fix of another file.
func TestSplitDoesNotBlameAFixForAnother(t *testing.T) {
	in := func(file string, names ...string) (candidates []*Candidate) {
		for _, id := range names {
			candidates = append(candidates, candidateIn(id, file))
		}
		return candidates
	}
	has := slices.Contains[[]string]
	for name, sample := range map[string]struct {
		candidates []*Candidate
		innocent   string
		check      typeCheck
	}{
		"a refused fix of another file causes it": {append(in("route.ts", "innocent"), in("reader.ts", "cause")...), "innocent",
			func(present []string) map[string]string {
				switch {
				case !has(present, "cause"):
					return map[string]string{}
				case !has(present, "innocent"):
					// route.ts, which nothing edits now, has the error too.
					return nil
				}
				return map[string]string{"route.ts": "error of cause", "reader.ts": "error of cause"}
			}},
		"it stays without the fixes of its file": {append(in("route.ts", "innocent"), in("reader.ts", "cause")...), "innocent",
			func(present []string) map[string]string {
				if has(present, "innocent") {
					return map[string]string{"route.ts": "type error"}
				}
				return nil
			}},
		"two fixes accepted in one round cause it": {
			append(in("route.ts", "route-first", "route-bad", "annotates", "route-next", "innocent"), in("reader.ts", "reader-bad", "reader-next", "reader-third", "returns-text", "reader-last")...), "innocent",
			func(present []string) map[string]string {
				reasons := map[string]string{}
				if has(present, "route-bad") || has(present, "annotates") && has(present, "returns-text") {
					reasons["route.ts"] = "type error"
				}
				if has(present, "reader-bad") {
					reasons["reader.ts"] = "type error"
				}
				return reasons
			}},
		"its own file has wrong fixes too": {
			slices.Concat(in("route.ts", "route-first", "innocent", "route-bad"), in("reader.ts", "reader-bad", "breaks-both", "reader-good"), in("route.ts", "route-last-bad")), "innocent",
			func(present []string) map[string]string {
				reasons := map[string]string{}
				if has(present, "route-bad") || has(present, "route-last-bad") || has(present, "breaks-both") {
					reasons["route.ts"] = "type error"
				}
				if has(present, "reader-bad") || has(present, "breaks-both") {
					reasons["reader.ts"] = "type error"
				}
				return reasons
			}},
	} {
		t.Run(name, func(t *testing.T) {
			if result, _ := splitWith(t, sample.candidates, sample.check); result != nil && slices.Contains(refusedBy(result), sample.innocent) {
				t.Errorf("refused %q", refusedBy(result))
			}
		})
	}
}
