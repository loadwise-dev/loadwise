package fixhistory

// Saves the outcomes of a review in the fix history.

import (
	"errors"
	"io"
	"path/filepath"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

// Checkers is the checkers in their report order.
func Checkers() []Checker { return slices.Clone(checkers) }

// Anchorer reads the anchor of a reviewed line, as an object with rootFile, lineHash and contextHash, or nil when the
// file or line cannot be read.
type Anchorer func(historyRoot string, reviewed *jsv.Object) *jsv.Object

var rememberedStatuses = []string{"false-positive", "intentional"}

var outcomeFields = []string{"id", "checker", "ruleId", "file", "line", "column", "status", "evidence"}

var comparedFields = append(slices.Clone(outcomeFields), "lineHash", "contextHash")

func sameOutcome(previous, current *jsv.Object) bool {
	if previous == nil {
		return false
	}
	for _, field := range comparedFields {
		if previous.Get(field) != current.Get(field) {
			return false
		}
	}
	return true
}

// currentAnchor drops the anchor of a decision made about code that has changed since its report was produced, so it
// is kept as evidence and cannot hide whatever now sits at that line.
func currentAnchor(reviewed, anchor *jsv.Object, warnings io.Writer) *jsv.Object {
	if anchor == nil {
		return nil
	}
	changed := func(field string) bool {
		captured := reviewed.Get(field)
		return !jsv.IsUndefined(captured) && captured != anchor.Get(field)
	}
	if !changed("lineHash") && !changed("contextHash") {
		return anchor
	}
	// A successful edit normally changes the reviewed line. Only suppression decisions need a fresh anchor.
	if slices.Contains(rememberedStatuses, reviewed.Str("status")) {
		warn(warnings, "Not remembering "+reviewed.Str("checker")+"/"+reviewed.Str("id")+": "+templateText(reviewed.Get("file"))+
			":"+templateText(reviewed.Get("line"))+" changed since the report was produced. Rescan and review it again.")
	}
	return nil
}

// recordingStore is where new decisions go: the opted-in history, else the agent session's.
func recordingStore(project string) (Storage, error) {
	histories, err := recording(project)
	if err != nil {
		return Storage{}, err
	}
	if len(histories) > 0 {
		return histories[0], nil
	}
	if !IsAgentSession() {
		return Storage{}, errors.New("Initialize local review history with loadwise agent init before saving outcomes.")
	}
	return Create(project, AgentOnlySuffix)
}

// SaveReviewOutcomes records the decisions that differ from the latest saved ones and returns how many there were.
func SaveReviewOutcomes(project string, outcomes []*jsv.Object, anchor Anchorer, warnings io.Writer) (int, error) {
	histories, err := readable(project)
	if err != nil {
		return 0, err
	}
	history, err := recordingStore(project)
	if err != nil {
		return 0, err
	}
	latest, err := latestReviews(histories)
	if err != nil {
		return 0, err
	}
	previous := map[string]*jsv.Object{}
	key := func(outcome *jsv.Object) string {
		return templateText(outcome.Get("checker")) + "/" + templateText(outcome.Get("id"))
	}
	for _, outcome := range latest {
		previous[key(outcome)] = outcome
	}
	changed := []any{}
	for _, reviewed := range outcomes {
		outcome := jsv.NewObject()
		for _, field := range outcomeFields {
			outcome.Set(field, reviewed.Get(field))
		}
		if file, ok := reviewed.String("file"); ok {
			if !filepath.IsAbs(file) {
				file = filepath.Join(project, file)
			}
			resolved := reviewed.Clone()
			resolved.Set("file", Resolve(file))
			found := anchor(history.Root, resolved)
			if current := currentAnchor(reviewed, found, warnings); current != nil {
				setMembers(outcome, current)
			}
		}
		if !sameOutcome(previous[key(outcome)], outcome) {
			changed = append(changed, outcome)
		}
	}
	if len(changed) == 0 {
		return 0, nil
	}
	record := jsv.NewObject(jsv.Member{Key: "outcomes", Value: changed})
	_, err = writeRecord(history.Directory, ".review.json", record, nil)
	return len(changed), err
}

func setMembers(target, source *jsv.Object) {
	for _, member := range source.Members() {
		target.Set(member.Key, member.Value)
	}
}
