package checkrun

// --write-baseline with several checkers: runInSequence of lib/shared/check.ts. Each checker runs as a check of its
// own, one after another, because they rewrite one file, and none shares a scan or its notes with another.

import (
	"errors"
	"maps"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

var errInSequence = errors.New("check: the checkers run in sequence")

// scanInSequence is scanCheck for each of selected in turn, as one scan of them all.
func scanInSequence(options Options, selected []string, adjust func(*lwconfig.CheckOptions) error) (*checkScan, error) {
	var combined *checkScan
	for _, checker := range selected {
		ownNotes := 0
		next, err := scanCheck(options, func(check *lwconfig.CheckOptions) error {
			ownNotes = len(check.Notes)
			check.Selected = []string{checker}
			return adjust(check)
		})
		if err != nil {
			return nil, err
		}
		if combined == nil {
			combined = next
			continue
		}
		// Check's own notes print once.
		combined.context.Plan.Notes = append(combined.context.Plan.Notes, next.context.Plan.Notes[ownNotes:]...)
		combined.runs = append(combined.runs, next.runs...)
		combined.notices.add(next.context.Env.Dismissals)
		maps.Copy(combined.verdicts.hiddenByVerdict, next.verdicts.hiddenByVerdict)
	}
	combined.context.Plan.Check.Selected = selected
	return combined, nil
}
