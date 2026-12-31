package fix

// The write tracker for `<checker> --fix`, which writes each fix as it is accepted: a later fix of the same scan is
// moved to where its lines are now, and the changed rows are formatted at the end of the run.

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// lineWrite is one write in the rows the file had before it.
type lineWrite struct{ row, removed, delta int }

// writtenChange is a change as it was written, with the object that the fix history keeps of it.
type writtenChange struct {
	edit.Change
	recorded *jsv.Object
}

type writeTracker struct {
	// base is the folder the files of the fixes are relative to.
	base     string
	segments *jskit.Map[string, []edit.Segment]
	writes   map[string][]lineWrite
	// changes are all written changes. The index of one names it as the owner of its rows.
	changes []writtenChange
}

func newWriteTracker(base string) *writeTracker {
	return &writeTracker{base: base, segments: jskit.NewMap[string, []edit.Segment](), writes: map[string][]lineWrite{}}
}

// record takes the changes of one write, in the rows each file had before it. The last one comes first, so the rows of
// the others still hold.
func (tracker *writeTracker) record(changes []writtenChange) {
	ordered := slices.Clone(changes)
	slices.SortStableFunc(ordered, func(left, right writtenChange) int { return right.Line - left.Line })
	for _, change := range ordered {
		owner := strconv.Itoa(len(tracker.changes))
		tracker.changes = append(tracker.changes, change)
		file, added := fixwrite.Resolve(tracker.base, change.File), len(edit.SplitRows(change.After))
		if change.Create {
			tracker.segments.Set(file, []edit.Segment{{Length: added, Owners: []string{owner}}})
			continue
		}
		row, removed := change.Line-1, len(edit.SplitRows(change.Before))
		tracker.writes[file] = append(tracker.writes[file], lineWrite{row, removed, added - removed})
		segments, known := tracker.segments.Get(file)
		if !known {
			// The rows below the last write are never counted, so the file starts as one open-ended run.
			segments = []edit.Segment{{Length: edit.OpenEnded, OriginalLength: edit.OpenEnded}}
		}
		region := edit.Region{First: row, BeforeEnd: row + removed, AfterEnd: row + added}
		tracker.segments.Set(file, edit.ReplaceRows(segments, region, []string{owner}))
	}
}

// rebased moves each change past the rows that earlier writes added or removed above it.
func (tracker *writeTracker) rebased(changes []edit.Change) []edit.Change {
	moved := slices.Clone(changes)
	for index, change := range moved {
		if change.Create {
			continue
		}
		row := change.Line - 1
		for _, write := range tracker.writes[fixwrite.Resolve(tracker.base, change.File)] {
			if write.row+write.removed <= row {
				row += write.delta
			}
		}
		moved[index].Line = row + 1
	}
	return moved
}

func (tracker *writeTracker) beforeRowsOf(segment edit.Segment, _ int) []string {
	var rows []string
	for _, owner := range segment.Owners {
		index, _ := strconv.Atoi(owner)
		if change := tracker.changes[index]; !change.Create {
			rows = append(rows, edit.SplitRows(change.Before)...)
		}
	}
	return rows
}

// format formats the written rows of the files inside root and records them as they read then. The edits are on disk
// already, so what cannot be formatted is only noted.
func (tracker *writeTracker) format(root, node string, note func(string)) {
	physicalRoot, err := observed.Realpath(root)
	if err != nil {
		note("Could not format applied fixes: " + err.Error())
		return
	}
	var pending []trackedFile
	var requests []formatFile
	for _, file := range tracker.segments.Keys() {
		if !javaScriptFile.MatchString(file) || !system.IsPathInside(root, file) && !system.IsPathInside(physicalRoot, file) {
			continue
		}
		target, ok := authorizedTarget(file, physicalRoot)
		if !ok {
			continue
		}
		text, err := fixwrite.ReadText(target)
		if err != nil {
			note("Could not format applied fixes: " + err.Error())
			continue
		}
		segments, _ := tracker.segments.Get(file)
		ranges := edit.RangesOf(segments)
		if len(ranges) > 0 && ranges[len(ranges)-1].End > len(edit.SplitRows(text)) {
			note("Left " + file + " unformatted because it changed after its fixes were applied.")
			continue
		}
		pending = append(pending, trackedFile{formattedFile{file: file, text: text, segments: segments, beforeRowsOf: tracker.beforeRowsOf}, target})
		if len(ranges) > 0 {
			requests = append(requests, formatFile{file, text, ranges})
		}
	}
	results := formatRanges(requests, root, node, note)
	for _, file := range pending {
		text, segments, err := file.format(results[file.file])
		written := false
		if err == nil {
			written, err = file.publish(text, physicalRoot)
		}
		if err != nil {
			note("Could not format applied fixes: " + err.Error())
		}
		if !written {
			continue
		}
		for owner, hunk := range edit.OwnedHunks(segments, nil, edit.SplitRows(text)) {
			index, _ := strconv.Atoi(owner)
			tracker.changes[index].recorded.Set("after", hunk.After)
		}
	}
}

// trackedFile is a file whose formatted text may replace it only while it is still the same authorized file with the same
// text: a formatter can run code of the project.
type trackedFile struct {
	formattedFile
	target string
}

func authorizedTarget(file, physicalRoot string) (string, bool) {
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || fixwrite.HardLinkCount(file, info) != 1 {
		return "", false
	}
	target, err := observed.Realpath(file)
	return target, err == nil && system.IsPathInside(physicalRoot, target)
}

var errChangedWhileFormatting = errors.New("File changed during formatting")

func (file trackedFile) publish(text, physicalRoot string) (bool, error) {
	if text == file.text {
		return false, nil
	}
	if syntaxError, err := (diagnoser{}).introducedSyntaxError(file.file, &file.text, &text); err != nil || syntaxError != "" {
		return false, err
	}
	unchanged := func() error {
		target, ok := authorizedTarget(file.file, physicalRoot)
		if !ok || target != file.target {
			return errChangedWhileFormatting
		}
		current, err := fixwrite.CurrentText(target)
		if err == nil && (current == nil || *current != file.text) {
			return errChangedWhileFormatting
		}
		return err
	}
	if unchanged() != nil {
		return false, nil
	}
	err := fixwrite.WithTargetClaim(file.target, func() error {
		return fixwrite.WriteResolvedFileAtomic(file.target, text, unchanged)
	})
	if errors.Is(err, errChangedWhileFormatting) || errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// fixRecorder collects the changes of one fix, for the fix history and, once they are written, for the tracker.
type fixRecorder struct {
	tracker *writeTracker
	history *fixhistory.CheckerRun
	record  func(*jsv.Object)
	written []writtenChange
}

func newFixRecorder(tracker *writeTracker, history *fixhistory.CheckerRun) *fixRecorder {
	recorder := &fixRecorder{tracker: tracker, history: history, record: func(*jsv.Object) {}}
	if history != nil {
		recorder.record = history.Begin()
	}
	return recorder
}

func (recorder *fixRecorder) capture(change edit.Change) {
	written := writtenChange{change, change.Object()}
	recorder.written = append(recorder.written, written)
	recorder.record(written.recorded)
}

func (recorder *fixRecorder) changes() []edit.Change {
	changes := make([]edit.Change, len(recorder.written))
	for index, written := range recorder.written {
		changes[index] = written.Change
	}
	return changes
}

// commit is called once the finding's changes are on disk.
func (recorder *fixRecorder) commit(finding *jsv.Object) {
	recorder.tracker.record(recorder.written)
	if recorder.history != nil {
		recorder.history.Accept(finding)
	}
}

// recover records what was planned when a failed write could not be undone.
func (recorder *fixRecorder) recover(finding *jsv.Object, err error) {
	var unrestored *fixwrite.UnrestoredError
	if recorder.history == nil || !errors.As(err, &unrestored) {
		return
	}
	planned := make([]any, len(recorder.written))
	for index, written := range recorder.written {
		planned[index] = written.recorded
	}
	if len(planned) == 0 {
		recorder.history.Plan(finding, nil)
		return
	}
	recorder.history.Plan(finding, &planned)
}
