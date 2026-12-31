package fix

// Which fixes a run may apply. A fix marked for review can change behaviour; one marked for explicit selection must be
// chosen by itself. Apply refuses both unless its caller states the approval that covers them.

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// Approval is what the user agreed to. The zero value covers automatic fixes only.
type Approval int

const (
	// ApprovedAutomatic covers the fixes that need no review.
	ApprovedAutomatic Approval = iota
	// ApprovedReview also covers review-marked fixes, as --all and --unsafe-fixes do.
	ApprovedReview
	// ApprovedEach covers every fix passed: the user chose each one by its id or after seeing it.
	ApprovedEach
)

const notApproved = "This fix requires individual review and was not approved."

// NeedsReview is needsFixReview: the fix must not be applied without approval.
func NeedsReview(generated *jsv.Object) bool {
	return jsv.Truthy(generated.Get("requiresReview")) || needsSelection(generated)
}

func needsSelection(generated *jsv.Object) bool {
	return jsv.Truthy(generated.Get("requiresExplicitSelection"))
}

func (approval Approval) covers(generated *jsv.Object) bool {
	switch approval {
	case ApprovedEach:
		return true
	case ApprovedReview:
		return !needsSelection(generated)
	}
	return !NeedsReview(generated)
}

// withoutUnapproved takes out the fixes the approval does not cover.
func withoutUnapproved(findings []*jsv.Object, approval Approval) (approved []*jsv.Object, refused []Refusal) {
	for _, finding := range findings {
		if generated := finding.Object("fix"); generated != nil && !approval.covers(generated) {
			refused = append(refused, Refusal{finding, notApproved})
			continue
		}
		approved = append(approved, finding)
	}
	return approved, refused
}

// Selection is the findings to classify, with what else of the scan decides about them.
type Selection struct {
	Findings []*jsv.Object
	// Reservations are the findings whose review edits keep their lines from other fixes; nil means Findings. A run for
	// named ids or rules passes the whole scan.
	Reservations []*jsv.Object
	// Held are findings that wait for --id. They reserve no lines, so listing them changes no other fix.
	Held map[*jsv.Object]bool
	// ByID is true when the user named each finding.
	ByID bool
	// Guard limits the edits to a scope; nil allows every line.
	Guard *Guard
}

// Classified are the findings by what may happen to them.
type Classified struct {
	Automatic, Manual, Review []*jsv.Object
	OutsideScope              []Refusal
}

// outsideReasons says for each fix outside the scope why it is refused.
func (classified *Classified) outsideReasons() string {
	reasons := make([]string, len(classified.OutsideScope))
	for index, refused := range classified.OutsideScope {
		reasons[index] = "#" + refused.Finding.Str("id") + ": " + refused.Reason
	}
	return strings.Join(reasons, "\n")
}

type lineSpan struct{ first, last int }

type reservedLines map[string][]lineSpan

func (reserved reservedLines) touches(changes []edit.Change, keyOf func(string) (string, error)) (bool, error) {
	if len(reserved) == 0 {
		return false, nil
	}
	for _, change := range changes {
		file, err := keyOf(change.File)
		if err != nil {
			return false, err
		}
		first, last := HunkRange(change)
		if slices.ContainsFunc(reserved[file], func(span lineSpan) bool { return first <= span.last && span.first <= last }) {
			return true, nil
		}
	}
	return false, nil
}

const (
	outsideScope = "The complete fix extends outside the selected workspace or changed lines, or the staged file has unstaged edits. Review the diff and rescan the selected scope."
	overlapsEdit = "An overlapping edit requires individual approval. Review the overlapping fixes and rescan."
)

// Classify separates the findings that can be fixed at once from those that need approval, have no fix or leave the
// scope.
func Classify(directory string, selection Selection) (*Classified, error) {
	targets := map[string]string{}
	keyOf := func(file string) (string, error) {
		if key, known := targets[file]; known {
			return key, nil
		}
		real, err := fixwrite.RealTarget(fixwrite.Resolve(directory, file))
		if err != nil {
			return "", err
		}
		targets[file] = system.FileKey(real)
		return targets[file], nil
	}
	// Selecting an automatic edit does not approve a different, overlapping review edit.
	var selected map[*jsv.Object]bool
	reservations := selection.Findings
	if selection.Reservations != nil {
		reservations = selection.Reservations
		if selection.ByID {
			selected = map[*jsv.Object]bool{}
			for _, finding := range selection.Findings {
				selected[finding] = true
			}
		}
	}
	reviewed, explicit := reservedLines{}, reservedLines{}
	for _, finding := range reservations {
		candidate := CandidateOf(finding)
		if candidate == nil || !NeedsReview(finding.Object("fix")) || selection.Held[finding] || selected[finding] {
			continue
		}
		reserved := reviewed
		if needsSelection(finding.Object("fix")) {
			reserved = explicit
		}
		for _, change := range candidate.Changes {
			file, err := keyOf(change.File)
			if err != nil {
				return nil, err
			}
			first, last := HunkRange(change)
			reserved[file] = append(reserved[file], lineSpan{first, last})
		}
	}
	result := &Classified{}
	for _, finding := range selection.Findings {
		candidate := CandidateOf(finding)
		if candidate == nil {
			result.Manual = append(result.Manual, finding)
			continue
		}
		allowed, err := selection.Guard.allows(candidate.Changes)
		if err != nil {
			return nil, err
		}
		if !allowed {
			result.OutsideScope = append(result.OutsideScope, Refusal{finding, outsideScope})
			continue
		}
		generated := finding.Object("fix")
		overlapsExplicit := false
		if !needsSelection(generated) {
			if overlapsExplicit, err = explicit.touches(candidate.Changes, keyOf); err != nil {
				return nil, err
			}
		}
		overlapsReviewed, err := reviewed.touches(candidate.Changes, keyOf)
		if err != nil {
			return nil, err
		}
		switch {
		case overlapsExplicit && !selection.ByID:
			// --all may approve ordinary review edits, but cannot consume an explicit edit through another finding.
			result.Review = append(result.Review, withSelectionRequired(finding))
		case NeedsReview(generated):
			result.Review = append(result.Review, finding)
		case !overlapsExplicit && !overlapsReviewed:
			result.Automatic = append(result.Automatic, finding)
		case selected != nil:
			result.OutsideScope = append(result.OutsideScope, Refusal{finding, overlapsEdit})
		default:
			result.Review = append(result.Review, finding)
		}
	}
	return result, nil
}

// withSelectionRequired is a copy of the finding whose fix has to be chosen by itself.
func withSelectionRequired(finding *jsv.Object) *jsv.Object {
	waiting, generated := finding.Clone(), finding.Object("fix").Clone()
	generated.Set("requiresExplicitSelection", true)
	waiting.Set("fix", generated)
	return waiting
}

// Approved are the classified fixes the approval covers, and the review-marked ones left pending. An automatic edit that
// overlaps a review edit is among Review without a mark of its own, so it is pending until review edits are approved.
func (classified *Classified) Approved(approval Approval) (approved, pending []*jsv.Object) {
	approved = slices.Clone(classified.Automatic)
	for _, finding := range classified.Review {
		if approval != ApprovedAutomatic && approval.covers(finding.Object("fix")) {
			approved = append(approved, finding)
		} else {
			pending = append(pending, finding)
		}
	}
	return approved, pending
}
