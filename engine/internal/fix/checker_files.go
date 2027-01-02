package fix

// File access and write tracking for `<checker> --fix`: how it writes one accepted fix.

import (
	"errors"
	"path/filepath"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreproject"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

const introducedConflict = "%s: the fix would introduce a binding conflict (%s)"

// pendingFix holds the writes of one fix back until the text of every file has passed the syntax check, so a refused fix
// writes nothing.
type pendingFix struct {
	access    *fixwrite.ProjectAccess
	known     diagnoser
	originals map[string]*string
	edits     []fixwrite.Edit
}

func (pending *pendingFix) read(file string) (*string, error) {
	text, err := pending.access.ReadFile(file)
	if err != nil {
		return nil, err
	}
	pending.originals[file] = &text
	return &text, nil
}

func (pending *pendingFix) write(file, text string) error {
	pending.edits = append(pending.edits, fixwrite.Edit{File: file, Before: pending.originals[file], After: &text})
	return nil
}

func (pending *pendingFix) commit(beforeWrite func() error) error {
	for _, update := range pending.edits {
		reason, err := pending.known.refusal(update, introducedConflict)
		if err != nil {
			return err
		}
		if reason != "" {
			return errors.New(reason)
		}
	}
	return pending.access.WriteFiles(pending.edits, beforeWrite)
}

// repositoriesOf are the repositories of the scanned projects. A fix can write beside its project, such as to a schema at
// a monorepo's root, but never outside the repository that holds the project.
func repositoriesOf(cwd string, roots []string) []string {
	files := engine.NewSession().FS()
	repositories := make([]string, len(roots))
	for index, root := range roots {
		project := fixwrite.Resolve(cwd, schema.FindProjectRoot(files, filepath.ToSlash(fixwrite.Resolve(cwd, root))))
		repositories[index] = project
		if repository := coreproject.RepositoryRoot(files, filepath.ToSlash(project), nil); repository != nil {
			repositories[index] = fixwrite.Resolve(cwd, *repository)
		}
	}
	return repositories
}

// provenWrite is what this run made of a file under one source proof.
type provenWrite struct{ before, after, proof string }

// sourceFixer applies the fixes of a perf, rel, sec or a11y run. The files of its findings are relative to the working
// directory.
type sourceFixer struct {
	access  *fixwrite.ProjectAccess
	tracker *writeTracker
	known   diagnoser
	proven  map[string]provenWrite
}

func newSourceFixer(cwd string, roots []string) (*sourceFixer, error) {
	access, err := fixwrite.NewProjectAccess(repositoriesOf(cwd, roots), cwd)
	return &sourceFixer{access: access, tracker: newWriteTracker(cwd), known: diagnoser{}, proven: map[string]provenWrite{}}, err
}

func (fixer *sourceFixer) provenKey(file string) string {
	real, err := fixwrite.RealTarget(fixwrite.Resolve(fixer.tracker.base, file))
	if err != nil {
		return ""
	}
	return system.FileKey(real)
}

// original is current as the scan saw it when only edits under the same proof have changed it since.
func (fixer *sourceFixer) original(file, current, proof string) string {
	if proof == "" {
		return current
	}
	if write, known := fixer.proven[fixer.provenKey(file)]; known && write.proof == proof && write.after == current {
		return write.before
	}
	return current
}

// apply applies the finding's fix where earlier fixes of the run have moved its lines, and returns the changes that did
// not land at their reported line.
func (fixer *sourceFixer) apply(finding *jsv.Object, recorder *fixRecorder) ([]edit.Relocated, error) {
	generated := finding.Object("fix")
	guarded := generated.Has("sourceSnapshot")
	snapshot := parseSnapshot(generated.Get("sourceSnapshot"))
	proof := ""
	if guarded && slices.Contains(compatibleSnapshotRules, finding.Str("ruleId")) {
		proof = jsv.MustStringify(generated.Get("sourceSnapshot"), 0)
	}
	unchanged := func() error {
		if guarded && !snapshot.matches(fixer.access, func(file string, maximumBytes int64) (string, bool, error) {
			text, ok, err := fixer.access.ReadSnapshotText(file, maximumBytes)
			return fixer.original(file, text, proof), ok, err
		}) {
			return errors.New(staleSourceSnapshot)
		}
		return nil
	}
	if err := unchanged(); err != nil {
		return nil, err
	}
	shown := CandidateOf(finding).Changes
	changes := make([]edit.Change, len(shown))
	for index, change := range shown {
		changes[index] = matchingChange(change)
	}
	rebased := fixer.tracker.rebased(changes)
	pending := &pendingFix{access: fixer.access, known: fixer.known, originals: map[string]*string{}}
	if _, err := edit.ApplyFix(rebased, edit.Files{Read: pending.read, Write: pending.write}, edit.Options{Capture: recorder.capture}); err != nil {
		return nil, err
	}
	if err := pending.commit(unchanged); err != nil {
		return nil, err
	}
	if proof != "" {
		for _, update := range pending.edits {
			if update.Before != nil {
				fixer.proven[fixer.provenKey(update.File)] = provenWrite{fixer.original(update.File, *update.Before, proof), *update.After, proof}
			}
		}
	}
	return edit.RelocatedChanges(rebased, recorder.changes(), shown), nil
}

// lineWritten is what this run wrote to a file last. Findings of one import share a rewrite, so once it is written the
// others' original lines are gone; this tells that apart from an edit made since the scan.
type lineWritten struct {
	text, snapshotHash string
	changes            map[lineSource]string
}

// Match the original scan coordinates even when another fix has shifted the rows.
type lineSource struct {
	line   int
	before string
}

// lineFixer applies the fixes of a `maint` run one by one. The files of its findings are relative to the scanned folder.
type lineFixer struct {
	root    string
	access  *fixwrite.ProjectAccess
	tracker *writeTracker
	known   diagnoser
	written map[string]lineWritten
}

func newLineFixer(root string) (*lineFixer, error) {
	access, err := fixwrite.NewProjectAccess([]string{root}, root)
	return &lineFixer{root: root, access: access, tracker: newWriteTracker(root), known: diagnoser{}, written: map[string]lineWritten{}}, err
}

func (fixer *lineFixer) apply(finding *jsv.Object, recorder *fixRecorder) ([]edit.Relocated, error) {
	shown := CandidateOf(finding).Changes
	rebased := fixer.tracker.rebased(shown)
	if slices.ContainsFunc(rebased, func(change edit.Change) bool { return change.Create }) {
		return nil, fixer.applyTogether(finding, rebased, recorder)
	}
	pending := &pendingFix{access: fixer.access, known: fixer.known, originals: map[string]*string{}}
	snapshotFile, snapshotHash, err := fixer.checkSnapshot(finding, rebased, pending)
	if err != nil {
		return nil, err
	}
	type fileChanges struct{ original, current []edit.Change }
	byFile := jskit.NewMap[string, fileChanges]()
	for index, change := range shown {
		group, _ := byFile.Get(change.File)
		group.original = append(group.original, change)
		group.current = append(group.current, rebased[index])
		byFile.Set(change.File, group)
	}
	var sharedFile string
	for _, file := range byFile.Keys() {
		group, _ := byFile.Get(file)
		current, err := pending.read(file)
		if err != nil {
			return nil, err
		}
		written := fixer.written[file]
		text, err := edit.ApplyEvery(*current, group.current, recorder.capture, func(index int) (string, bool) {
			change := group.original[index]
			after, found := written.changes[lineSource{change.Line, change.Before}]
			return after, found && written.text == *current
		})
		if err != nil {
			if err.Error() == edit.AlreadyApplied {
				sharedFile = file
				continue
			}
			return nil, errors.New(file + ": " + err.Error())
		}
		_ = pending.write(file, text)
	}
	if sharedFile != "" {
		if len(pending.edits) > 0 {
			return nil, errors.New(edit.PartiallyApplied)
		}
		return nil, errors.New(sharedFile + ": " + edit.AlreadyApplied)
	}
	if err := pending.commit(nil); err != nil {
		return nil, err
	}
	for _, update := range pending.edits {
		group, _ := byFile.Get(update.File)
		written := lineWritten{text: *update.After, changes: fixer.written[update.File].changes}
		if written.changes == nil || fixer.written[update.File].text != *update.Before {
			written.changes = map[lineSource]string{}
		}
		for _, change := range group.original {
			written.changes[lineSource{change.Line, change.Before}] = change.After
		}
		if update.File == snapshotFile {
			written.snapshotHash = snapshotHash
		}
		fixer.written[update.File] = written
	}
	return edit.RelocatedChanges(rebased, recorder.changes(), shown), nil
}

// checkSnapshot refuses a fix whose source proof no longer holds. Independent edits from the same snapshot of one file can
// follow each other; any other edit in between ends the proof. file is that one file, "" when there is none.
func (fixer *lineFixer) checkSnapshot(finding *jsv.Object, changes []edit.Change, pending *pendingFix) (file, hash string, err error) {
	generated := finding.Object("fix")
	if !generated.Has("sourceSnapshot") {
		return "", "", nil
	}
	snapshot := parseSnapshot(generated.Get("sourceSnapshot"))
	if len(snapshot.files) == 1 && !slices.ContainsFunc(changes, func(change edit.Change) bool { return change.File != snapshot.files[0] }) {
		file = snapshot.files[0]
		current, err := pending.read(file)
		if err != nil {
			return "", "", err
		}
		if previous, known := fixer.written[file]; known && previous.snapshotHash == snapshot.hash && previous.text == *current {
			return file, snapshot.hash, nil
		}
	}
	if !snapshot.matches(fixer.access, fixer.access.ReadSnapshotText) {
		return "", "", errors.New(staleSourceSnapshot)
	}
	return file, snapshot.hash, nil
}

// applyTogether applies a fix that adds a file: the new module and the code that uses it are written together or not at all.
func (fixer *lineFixer) applyTogether(finding *jsv.Object, rebased []edit.Change, recorder *fixRecorder) error {
	for _, change := range rebased {
		if err := fixer.access.RequireFixable(change.File); err != nil {
			return err
		}
	}
	moved := (&Candidate{Finding: finding, Changes: rebased, moved: true}).Object()
	written, err := applyApproved(fixer.root, []*jsv.Object{moved}, Selection{Findings: []*jsv.Object{moved}, ByID: true}, Options{})
	if err != nil {
		return err
	}
	if len(written.Refused) > 0 {
		return errors.New(written.Refused[0].Reason)
	}
	for _, change := range rebased {
		recorder.capture(change)
	}
	return nil
}

// applyApproved applies fixes that the user chose one by one.
func applyApproved(root string, approved []*jsv.Object, selection Selection, options Options) (*Written, error) {
	classified, err := Classify(root, selection)
	if err != nil {
		return nil, err
	}
	if options.RequireAll && len(classified.OutsideScope) > 0 {
		return nil, usage(classified.outsideReasons())
	}
	chosen, _ := classified.Approved(ApprovedEach)
	options.Directory, options.Approval, options.VerifyTypes = root, ApprovedEach, true
	written, err := Apply(chosen, options)
	if err != nil {
		return nil, err
	}
	written.Refused = slices.Concat(classified.OutsideScope, written.Refused)
	return written, nil
}
