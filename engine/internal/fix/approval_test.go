package fix

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/changes"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

const (
	reviewMark    = "requiresReview"
	selectionMark = "requiresExplicitSelection"
)

func marked(finding *jsv.Object, mark string) *jsv.Object {
	finding.Object("fix").Set(mark, true)
	return finding
}

func refusedIDs(refused []Refusal) string {
	findings := make([]*jsv.Object, len(refused))
	for index, refusal := range refused {
		findings[index] = refusal.Finding
	}
	return ids(findings)
}

func TestApplyRefusesWhatWasNotApproved(t *testing.T) {
	for name, sample := range map[string]struct {
		mark     string
		approval Approval
		written  bool
	}{
		"review, automatic run":    {reviewMark, ApprovedAutomatic, false},
		"review, approved":         {reviewMark, ApprovedReview, true},
		"review, chosen":           {reviewMark, ApprovedEach, true},
		"selection, automatic run": {selectionMark, ApprovedAutomatic, false},
		"selection, all approved":  {selectionMark, ApprovedReview, false},
		"selection, chosen":        {selectionMark, ApprovedEach, true},
	} {
		t.Run(name, func(t *testing.T) {
			before, after := "export const a = 1;\n", "export const a = 2;\n"
			for _, requireAll := range []bool{false, true} {
				root := project(t, map[string]string{"a.ts": before})
				finding := marked(fixOf("1", replace("a.ts", 1, "export const a = 1;", "export const a = 2;")), sample.mark)
				written, err := Apply([]*jsv.Object{finding}, Options{Directory: root, Approval: sample.approval, RequireAll: requireAll})
				expected := before
				if sample.written {
					expected = after
				}
				if text := textOf(t, root, "a.ts"); text != expected {
					t.Errorf("require all %v: %q", requireAll, text)
				}
				switch {
				case sample.written || !requireAll:
					if err != nil {
						t.Fatal(err)
					}
					if refused := refusals(written); strings.Contains(refused, notApproved) == sample.written {
						t.Errorf("refused %q", refused)
					}
				case err == nil || !strings.Contains(err.Error(), notApproved):
					t.Errorf("error %v", err)
				}
			}
		})
	}
}

func TestClassify(t *testing.T) {
	at := func(id string, line int) *jsv.Object { return fixOf(id, replace("a.ts", line, "x", "y")) }
	manual := jsv.NewObject(jsv.Member{Key: "id", Value: "manual"})
	for name, sample := range map[string]struct {
		selection                          func() Selection
		automatic, manual, review, refused string
		// all are the fixes applied when review edits are approved.
		all string
	}{
		"separate lines": {selection: func() Selection {
			return Selection{Findings: []*jsv.Object{at("1", 1), manual, marked(at("2", 5), reviewMark), marked(at("3", 9), selectionMark)}}
		}, automatic: "1", manual: "manual", review: "2,3", all: "1,2"},
		"an automatic edit over a review edit waits": {selection: func() Selection {
			return Selection{Findings: []*jsv.Object{at("1", 1), marked(at("2", 1), reviewMark)}}
		}, review: "1,2", all: "1,2"},
		"an automatic edit over an explicit one waits also for --all": {selection: func() Selection {
			return Selection{Findings: []*jsv.Object{at("1", 1), marked(at("2", 1), selectionMark)}}
		}, review: "1,2"},
		"a held finding reserves no lines": {selection: func() Selection {
			held := marked(at("2", 1), selectionMark)
			return Selection{Findings: []*jsv.Object{at("1", 1), held}, Held: map[*jsv.Object]bool{held: true}}
		}, automatic: "1", review: "2", all: "1"},
		"a named id over a review edit that was not named": {selection: func() Selection {
			named := at("1", 1)
			return Selection{Findings: []*jsv.Object{named}, Reservations: []*jsv.Object{named, marked(at("2", 1), reviewMark)}, ByID: true}
		}, refused: "1"},
		"both ids named": {selection: func() Selection {
			named := []*jsv.Object{at("1", 1), marked(at("2", 1), reviewMark)}
			return Selection{Findings: named, Reservations: named, ByID: true}
		}, automatic: "1", review: "2", all: "1,2"},
		"a named rule over a review edit of another rule": {selection: func() Selection {
			named := at("1", 1)
			return Selection{Findings: []*jsv.Object{named}, Reservations: []*jsv.Object{named, marked(at("2", 1), reviewMark)}}
		}, review: "1", all: "1"},
	} {
		t.Run(name, func(t *testing.T) {
			classified, err := Classify(t.TempDir(), sample.selection())
			if err != nil {
				t.Fatal(err)
			}
			automatic, _ := classified.Approved(ApprovedAutomatic)
			all, _ := classified.Approved(ApprovedReview)
			for _, pair := range [][3]string{
				{"automatic", ids(automatic), sample.automatic}, {"manual", ids(classified.Manual), sample.manual},
				{"review", ids(classified.Review), sample.review}, {"refused", refusedIDs(classified.OutsideScope), sample.refused},
				{"all", ids(all), sample.all},
			} {
				if pair[1] != pair[2] {
					t.Errorf("%s: %q, expected %q", pair[0], pair[1], pair[2])
				}
			}
		})
	}
}

func TestPreservesOutside(t *testing.T) {
	before := "a\nb\nc\nd\ne\n"
	for name, sample := range map[string]struct {
		after    string
		ranges   []changes.LineRange
		expected bool
	}{
		"inside one range":        {"a\nB\nB2\nc\nd\ne\n", []changes.LineRange{{Start: 2, End: 2}}, true},
		"before the range":        {"A\nb\nc\nd\ne\n", []changes.LineRange{{Start: 2, End: 2}}, false},
		"after the range":         {"a\nb\nc\nd\nE\n", []changes.LineRange{{Start: 2, End: 3}}, false},
		"a copy hides the change": {"a\nb\nc\nX\nc\nd\ne\n", []changes.LineRange{{Start: 5, End: 5}}, false},
		"between two ranges":      {"a\nb\nC\nd\ne\n", []changes.LineRange{{Start: 1, End: 1}, {Start: 5, End: 5}}, false},
		"in both ranges":          {"A\nb\nc\nd\nE\n", []changes.LineRange{{Start: 1, End: 1}, {Start: 5, End: 5}}, true},
	} {
		if found := preservesOutside(before, sample.after, sample.ranges); found != sample.expected {
			t.Errorf("%s: %v", name, found)
		}
	}
}
