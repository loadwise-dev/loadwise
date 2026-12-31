package fix

import (
	"math"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// Candidate is a finding with the changes its fix makes. The changes follow the text that other fixes of the run
// produce; Finding stays as the scan reported it.
type Candidate struct {
	Finding *jsv.Object
	Changes []edit.Change
	moved   bool
}

// CandidateOf is nil for a finding without a generated fix.
func CandidateOf(finding *jsv.Object) *Candidate {
	generated := finding.Object("fix")
	if generated == nil {
		return nil
	}
	candidate := &Candidate{Finding: finding}
	for _, object := range changeObjects(generated) {
		line, _ := object.Int("line")
		candidate.Changes = append(candidate.Changes, edit.Change{File: object.Str("file"), Line: line,
			Before: object.Str("before"), After: object.Str("after"), Create: jsv.Truthy(object.Get("create"))})
	}
	return candidate
}

// Candidates are those of the findings that have a fix.
func Candidates(findings []*jsv.Object) []*Candidate {
	var candidates []*Candidate
	for _, finding := range findings {
		if candidate := CandidateOf(finding); candidate != nil {
			candidates = append(candidates, candidate)
		}
	}
	return candidates
}

func changeObjects(generated *jsv.Object) []*jsv.Object {
	items, _ := generated.Array("changes")
	objects := make([]*jsv.Object, 0, len(items))
	for _, item := range items {
		if object, ok := item.(*jsv.Object); ok {
			objects = append(objects, object)
		}
	}
	return objects
}

// ID is the finding's id.
func (candidate *Candidate) ID() string { return candidate.Finding.Str("id") }

// Object is the finding with its changes as they were applied.
func (candidate *Candidate) Object() *jsv.Object {
	if !candidate.moved {
		return candidate.Finding
	}
	finding := candidate.Finding.Clone()
	generated := finding.Object("fix").Clone()
	changes := make([]any, 0, len(candidate.Changes))
	for index, original := range changeObjects(generated) {
		applied, change := original.Clone(), candidate.Changes[index]
		applied.Set("line", float64(change.Line))
		applied.Set("before", change.Before)
		applied.Set("after", change.After)
		changes = append(changes, applied)
	}
	generated.Set("changes", changes)
	finding.Set("fix", generated)
	return finding
}

func withoutByteOrderMark(text string) string {
	return strings.TrimPrefix(text, fixwrite.ByteOrderMark)
}

// matchingChange is the change as it is compared with text whose byte order mark was taken off.
func matchingChange(change edit.Change) edit.Change {
	if !change.Create && change.Line == 1 {
		change.Before, change.After = withoutByteOrderMark(change.Before), withoutByteOrderMark(change.After)
	}
	return change
}

// changeKey is equal for two changes that do the same to a file.
func changeKey(file string, change edit.Change) string {
	before, after := sitefix.Normalize(change.Before), sitefix.Normalize(change.After)
	return strings.Join([]string{system.FileKey(file), strconv.Itoa(change.Line), strconv.FormatBool(change.Create),
		strconv.Itoa(len(before)), before + after}, "\x00")
}

func lineCount(text string) int { return strings.Count(text, "\n") + 1 }

// HunkRange is the first and last line a change takes. A new file takes every line.
func HunkRange(change edit.Change) (first, last int) {
	if change.Create {
		return 1, math.MaxInt
	}
	return change.Line, change.Line + lineCount(change.Before) - 1
}
