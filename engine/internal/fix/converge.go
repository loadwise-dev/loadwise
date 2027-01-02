package fix

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

const maxFixPasses = 4

// Options say how a set of fixes is applied.
type Options struct {
	// Directory is the scanned folder, which the files of the findings are relative to.
	Directory string
	// DryRun works out the result and writes nothing.
	DryRun bool
	// Approval is what the user agreed to. Apply refuses a fix it does not cover, so by default review-marked fixes stay
	// out. A dry run writes nothing and shows them.
	Approval Approval
	// VerifyTypes refuses fixes that add type errors.
	VerifyTypes bool
	// RequireAll fails, with no file changed, unless every fix can be applied.
	// A refused selection returns the refusal report alongside the error.
	RequireAll bool
	// Format formats the edited lines; nil leaves them as the fixes wrote them. A dry run never formats.
	Format Formatter
	// Validate checks the final edits, once before they are staged and again just before they are written.
	Validate func(updates []fixwrite.Edit) error
	// Commit replaces the plain write of the edits. It has to call beforeWrite once everything is staged.
	Commit func(applied []*jsv.Object, updates []fixwrite.Edit, beforeWrite func() error) error
	// Note receives the notes for standard error.
	Note func(message string)
}

// Written is what a run did, or would do in a dry run.
type Written struct {
	// Applied are the findings with their changes as they were made.
	Applied []*jsv.Object
	Refused []Refusal
	// Skipped are the files left alone because they are not UTF-8. Their fixes are among Refused.
	Skipped []SkippedFile
	Updates []fixwrite.Edit
}

// Preview works out what applying the findings' fixes together would write. One finding previews that fix alone.
func Preview(findings []*jsv.Object, options Options) (*Written, error) {
	options.DryRun = true
	return Apply(findings, options)
}

// Apply applies the findings' fixes together. All of a run's files are written, or none is. Findings without a fix are
// left out. A caller that records the result takes fixwrite.HoldInterrupts in Commit and releases it after the record;
// held any earlier, it would keep Ctrl+C from ending a long type check.
func Apply(findings []*jsv.Object, options Options) (*Written, error) {
	r, err := newRun(options.Directory)
	if err != nil {
		return nil, err
	}
	var unapproved []Refusal
	if !options.DryRun {
		findings, unapproved = withoutUnapproved(findings, options.Approval)
	}
	readable := WithoutInvalidText(findings, func(file string) (string, error) {
		// A file outside the project is not read, not even to look at its encoding.
		if err := r.access.RequireFixable(file); err != nil {
			return "", err
		}
		real, err := r.target(file)
		if err != nil {
			return "", err
		}
		_, err = r.text(real)
		return "", err
	})
	refusals := slices.Concat(unapproved, readable.Refused)
	if options.RequireAll && len(readable.Skipped) > 0 {
		// The entire selection is blocked before staging. Keep the skipped files and account for the other IDs too.
		for _, candidate := range Candidates(readable.Findings) {
			refusals = append(refusals, Refusal{candidate.Finding, "Another selected fix targets a file with invalid UTF-8. No files changed."})
		}
		return &Written{Refused: refusals, Skipped: readable.Skipped}, selectionError(readable.Refused)
	}
	applied, refused, err := r.converge(Candidates(readable.Findings), options)
	if err != nil {
		return nil, err
	}
	for _, entry := range refused {
		refusals = append(refusals, Refusal{entry.candidate.Finding, entry.reason})
	}
	if options.RequireAll && len(refusals) > 0 {
		return refusedSelection(refusals, applied), selectionError(refusals)
	}
	written := &Written{Refused: refusals, Skipped: readable.Skipped, Updates: r.finalUpdates()}
	for _, candidate := range applied {
		written.Applied = append(written.Applied, candidate.Object())
	}
	return written, r.finish(applied, written, options)
}

// A failed all-or-nothing selection also blocks the otherwise eligible fixes.
func refusedSelection(refusals []Refusal, blocked []*Candidate) *Written {
	for _, candidate := range blocked {
		refusals = append(refusals, Refusal{candidate.Finding, "Another selected fix was refused. No files changed."})
	}
	return &Written{Refused: refusals}
}

// A batch validation failure before the first write invalidates every proposed change.
func batchRefusals(findings []*jsv.Object, reason string) []Refusal {
	var refusals []Refusal
	for _, finding := range findings {
		refusals = append(refusals, Refusal{finding, "Selected batch blocked by " + reason})
	}
	return refusals
}

func selectionError(refusals []Refusal) error {
	var reasons []string
	for _, entry := range refusals {
		reasons = append(reasons, "#"+entry.Finding.Str("id")+": "+entry.Reason)
	}
	return fixwrite.UsageError("Selected fixes could not all be applied. No files changed. " + strings.Join(reasons, "\n"))
}

func (r *run) converge(candidates []*Candidate, options Options) (applied []*Candidate, refused []refusedCandidate, err error) {
	pending := candidates
	for pass := 1; len(pending) > 0; pass++ {
		result, err := r.singlePass(pending, options)
		if err != nil {
			return nil, nil, err
		}
		applied, refused = append(applied, result.kept...), append(refused, result.refused...)
		if len(result.deferred) == 0 {
			break
		}
		if pass == maxFixPasses {
			for _, entry := range result.deferred {
				entry.reason = fmt.Sprintf("%s (stopped after reaching the %d-pass fix convergence limit; rerun fix to continue)", entry.reason, maxFixPasses)
				refused = append(refused, entry)
			}
			break
		}
		next, err := r.relocateDeferred(result.deferred, result.prior)
		if err != nil {
			return nil, nil, err
		}
		refused, pending = append(refused, next.refused...), next.kept
	}
	return applied, refused, nil
}

// finalUpdates are the files whose text the passes changed.
func (r *run) finalUpdates() []fixwrite.Edit {
	var updates []fixwrite.Edit
	r.originals.Each(func(file string, before *string) {
		after, staged := r.texts.Get(file)
		if staged && (before == nil || *before != after) {
			updates = append(updates, fixwrite.Edit{File: file, Before: before, After: &after})
		}
	})
	return updates
}

func (r *run) finish(applied []*Candidate, written *Written, options Options) error {
	updates := written.Updates
	validate := func() error {
		if options.Validate == nil {
			return nil
		}
		return options.Validate(updates)
	}
	if err := validate(); err != nil || len(updates) == 0 {
		return err
	}
	note := func(message string) {
		if message != "" && options.Note != nil {
			options.Note(message)
		}
	}
	if options.VerifyTypes {
		note(r.typeCheckSkippedNote(updates))
	}
	validateSnapshots := func() error {
		err := r.validateSourceSnapshots(applied)
		if _, refused := err.(fixwrite.UsageError); refused && options.RequireAll {
			*written = Written{Refused: batchRefusals(written.Applied, err.Error())}
		}
		return err
	}
	if options.DryRun {
		return validateSnapshots()
	}
	note(leftoverTemporaryNote(updates))
	beforeWrite := func() error {
		if err := validateSnapshots(); err != nil {
			return err
		}
		// The index or selected ref can change while the replacement files are staged.
		return validate()
	}
	if options.Commit != nil {
		return options.Commit(written.Applied, updates, beforeWrite)
	}
	return fixwrite.WriteBatch(updates, fixwrite.BatchHooks{BeforeWrite: beforeWrite})
}

// passResult is one pass: the fixes it staged, those refused for good, and those that wait for the next pass.
type passResult struct {
	split
	deferred []refusedCandidate
	// prior says by file key what the pass did to each file. A nil entry is a file whose rows cannot be followed.
	prior map[string]*appliedEdits
}

func (r *run) singlePass(pending []*Candidate, options Options) (*passResult, error) {
	creates, err := r.splitCreateConflicts(pending)
	if err != nil {
		return nil, err
	}
	overlaps, err := r.splitOverlapConflicts(creates.kept)
	if err != nil {
		return nil, err
	}
	result := &passResult{split: split{kept: overlaps.kept}, deferred: slices.Concat(creates.refused, overlaps.refused)}
	// The unchanged text of the files a rejected batch first edited, so that splitting it cannot lose sight of an error
	// one fix causes in a file only another fix edits.
	watched := jskit.NewMap[string, string]()
	for {
		staged, err := r.stage(result.kept)
		if err != nil {
			return nil, err
		}
		next, err := r.refuse(result.kept, staged, watched, options)
		if err != nil {
			return nil, err
		}
		if next != nil {
			result.refused, result.kept = append(result.refused, next.refused...), next.kept
			continue
		}
		if options.Format != nil && !options.DryRun {
			if err := r.formatStaged(result.kept, staged, watched, options); err != nil {
				return nil, err
			}
		}
		r.keep(result, staged)
		return result, nil
	}
}

// refuse takes out the fixes that cannot be kept, or is nil when all of them can.
func (r *run) refuse(kept []*Candidate, staged *staged, watched *jskit.Map[string, string], options Options) (*split, error) {
	// Fixes that cannot be staged leave first, so that every refusal after this is a type error.
	if staged.refusals.Len() > 0 {
		return r.splitRefusedFiles(kept, staged)
	}
	if !options.VerifyTypes || len(staged.updates) == 0 {
		return nil, nil
	}
	earlierError, err := r.checkTypes(staged.updates, staged.refusals, watched, nil)
	if err != nil || staged.refusals.Len() == 0 && earlierError == "" {
		return nil, err
	}
	for _, update := range staged.updates {
		if update.Before != nil && !r.texts.Has(update.File) {
			watched.Set(update.File, *update.Before)
		}
	}
	if earlierError != "" {
		return r.splitEarlierTypeError(kept, earlierError, watched)
	}
	return r.splitTypeRefusals(kept, staged.refusals, watched)
}

func (r *run) keep(result *passResult, staged *staged) {
	for _, update := range staged.updates {
		if !r.originals.Has(update.File) {
			r.originals.Set(update.File, update.Before)
		}
		r.texts.Set(update.File, *update.After)
	}
	if len(result.deferred) == 0 {
		return
	}
	result.prior = map[string]*appliedEdits{}
	for _, update := range staged.updates {
		result.prior[system.FileKey(update.File)] = editsOf(update, staged.hunks[update.File])
	}
}

// refusalInTrial turns an error of a trial into the reason its fixes are refused. A failure of the system stays one.
func refusalInTrial(err error, reason string) (string, error) {
	if system.ErrorCode(err) != "" {
		return "", err
	}
	return reason, nil
}

// trialRefusal is why the fixes cannot be staged together, or "". One that no longer applies to the text of earlier
// passes keeps the reason it was deferred for and is left for the next run.
func (r *run) trialRefusal(candidates []*Candidate, deferredReason string) (string, error) {
	staged, err := r.stage(candidates)
	if err != nil {
		return refusalInTrial(err, deferredReason)
	}
	return firstRefusal(staged), nil
}

func firstRefusal(staged *staged) string {
	if staged.refusals.Len() == 0 {
		return ""
	}
	return staged.refusals.Values()[0]
}

func byFileKey(reasons *jskit.Map[string, string]) *jskit.Map[string, string] {
	keyed := jskit.NewMap[string, string]()
	reasons.Each(func(file, reason string) { keyed.Set(system.FileKey(file), reason) })
	return keyed
}

// filesOf are the keys of the files a fix edits. They were resolved when the fix was first staged.
func (r *run) filesOf(candidate *Candidate) []string {
	files := make([]string, 0, len(candidate.Changes))
	for _, change := range candidate.Changes {
		if key, err := r.targetKey(change.File); err == nil {
			files = append(files, key)
		}
	}
	return files
}

// splitRefusedFiles: a file is refused as a whole, so one fix that breaks its syntax would refuse every other fix in
// it. Each fix on a refused file is staged alone and only those that fail alone are refused; the rest are staged again.
// Fixes that fail only together, such as a binding conflict, keep the refusal for the whole file.
func (r *run) splitRefusedFiles(candidates []*Candidate, staged *staged) (*split, error) {
	refusals := byFileKey(staged.refusals)
	var blocked []refusedCandidate
	for _, candidate := range candidates {
		if reason, found := firstReason(r.filesOf(candidate), refusals); found {
			blocked = append(blocked, refusedCandidate{candidate, reason})
		}
	}
	if len(blocked) == 0 {
		return nil, errors.New("No selected fix edits the refused file: " + firstRefusal(staged))
	}
	// Merging imports can move a change onto another edit after the range checks. Retry only the affected file's fixes in
	// scan order, so an overlap does not discard independent edits of that file.
	var accepted []*Candidate
	var refused []refusedCandidate
	if len(blocked) > 1 {
		for _, entry := range blocked {
			trial := append(slices.Clone(accepted), entry.candidate)
			reason, err := r.trialRefusal(trial, entry.reason)
			if err != nil {
				return nil, err
			}
			if reason != "" {
				refused = append(refused, refusedCandidate{entry.candidate, reason})
			} else if staged.overlapFile != "" {
				accepted = trial
			}
		}
	}
	if len(refused) == 0 {
		refused = blocked
	}
	left := map[*Candidate]bool{}
	for _, entry := range refused {
		left[entry.candidate] = true
	}
	return &split{without(candidates, left), refused}, nil
}

// splitEarlierTypeError: errors in files of earlier passes have no current file to blame. Each addition is checked
// against the accepted ones, so independent fixes survive and an unsafe combination cannot pass. A refused part is
// halved until the fix that causes the error is alone.
func (r *run) splitEarlierTypeError(candidates []*Candidate, earlierError string, watched *jskit.Map[string, string]) (*split, error) {
	result := &split{}
	waiting := halves(candidates)
	for len(waiting) > 0 {
		part := waiting[0]
		waiting = waiting[1:]
		reason, err := r.earlierErrorOf(slices.Concat(result.kept, part), part, watched)
		if err != nil {
			return nil, err
		}
		switch {
		case reason == "":
			result.kept = append(result.kept, part...)
		case len(part) == 1:
			result.refused = append(result.refused, refusedCandidate{part[0], reason})
		default:
			waiting = append(halves(part), waiting...)
		}
	}
	if len(result.refused) > 0 {
		return result, nil
	}
	// Without a refusal to attribute, avoid retrying the same failing batch.
	for _, candidate := range candidates {
		result.refused = append(result.refused, refusedCandidate{candidate, earlierError})
	}
	return &split{refused: result.refused}, nil
}

func (r *run) earlierErrorOf(trial, part []*Candidate, watched *jskit.Map[string, string]) (string, error) {
	staged, err := r.stage(trial)
	if err != nil {
		return refusalInTrial(err, err.Error())
	}
	own := map[string]bool{}
	for _, candidate := range part {
		for _, change := range candidate.Changes {
			file, err := r.target(change.File)
			if err != nil {
				return "", err
			}
			own[file] = true
		}
	}
	reason, err := r.checkTypes(staged.updates, staged.refusals, watched, own)
	if err != nil {
		return refusalInTrial(err, err.Error())
	}
	if reason == "" {
		reason = firstRefusal(staged)
	}
	return reason, nil
}

// splitTypeRefusals keeps the refused files watched, so an error that a fix elsewhere causes in one of them is not lost
// with its own fixes.
func (r *run) splitTypeRefusals(candidates []*Candidate, refusals, watched *jskit.Map[string, string]) (*split, error) {
	splitter := typeSplitter{filesOf: r.filesOf, check: func(trial []*Candidate) (*jskit.Map[string, string], error) {
		staged, err := r.stage(trial)
		if err != nil {
			// Some fixes can only be staged together, such as imports merged with those of another fix.
			_, err = refusalInTrial(err, "")
			return nil, err
		}
		if staged.refusals.Len() > 0 {
			return nil, nil
		}
		earlierError, err := r.checkTypes(staged.updates, staged.refusals, watched, nil)
		if err != nil {
			_, err = refusalInTrial(err, "")
			return nil, err
		}
		if earlierError != "" {
			return nil, nil
		}
		return byFileKey(staged.refusals), nil
	}}
	result, err := splitter.splitByTypeErrors(candidates, byFileKey(refusals))
	if err != nil || result != nil {
		return result, err
	}
	return r.splitEarlierTypeError(candidates, refusals.Values()[0], watched)
}
