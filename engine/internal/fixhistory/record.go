package fixhistory

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// Create opens, or makes, the private store of one kind that new history of the project goes to.
func Create(project, suffix string) (Storage, error) {
	roots, err := historyRoots(project)
	if err != nil {
		return Storage{}, err
	}
	storage, _, err := storageAt(roots[0], suffix, true)
	return storage, err
}

// Enable turns recording on for the project and returns where its history is kept.
func Enable(project string) (string, error) {
	storage, err := Create(project, "")
	return storage.Directory, err
}

func warn(warnings io.Writer, message string) {
	io.WriteString(warnings, system.StderrSafe(message)+"\n")
}

// forFix is the store a fix in the project is recorded in, or nil while history is off.
func forFix(project string, warnings io.Writer) *Storage {
	found, err := Existing(project, "")
	if err == nil && len(found) > 0 {
		return &found[0]
	}
	if err == nil && IsAgentSession() {
		var created Storage
		if created, err = Create(project, AgentOnlySuffix); err == nil {
			return &created
		}
	}
	if err != nil {
		warn(warnings, "Loadwise review history unavailable: "+err.Error())
	}
	return nil
}

// SourceProject is the one project that holds every one of files, or "" when they span projects.
func SourceProject(directory string, files []string, warnings io.Writer) string {
	if len(files) == 0 {
		return directory
	}
	var roots []string
	for _, file := range files {
		if root := FindProjectRoot(filepath.Dir(Resolve(file))); !slices.Contains(roots, root) {
			roots = append(roots, root)
		}
	}
	if len(roots) == 1 {
		return roots[0]
	}
	if IsAgentSession() || slices.ContainsFunc(roots, func(root string) bool { return forFix(root, warnings) != nil }) {
		warn(warnings, "Review history cannot record fixes spanning separate projects. Run each project separately to record its edits.")
	}
	return ""
}

var lastSequence atomic.Int64

// sequence orders records written in the same millisecond: strictly rising within a process.
func sequence() int64 {
	for {
		previous := lastSequence.Load()
		next := max(previous+1, time.Now().UnixNano())
		if lastSequence.CompareAndSwap(previous, next) {
			return next
		}
	}
}

func randomUUID() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	bytes[6] = bytes[6]&0x0f | 0x40
	bytes[8] = bytes[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", bytes[0:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:]), nil
}

// writeRecord adds one record and returns its ID. With a commit, the record is published as applying and committed
// under the run's reversal lock.
func writeRecord(directory, suffix string, data *jsv.Object, commit func(string) error) (string, error) {
	uuid, err := randomUUID()
	if err != nil {
		return "", err
	}
	now := time.Now()
	id := fmt.Sprintf("%d-%020d-%s", now.UnixMilli(), sequence(), uuid)
	record := jsv.NewObject(jsv.Member{Key: "at", Value: now.UTC().Format("2006-01-02T15:04:05.000Z")})
	for _, member := range data.Members() {
		record.Set(member.Key, member.Value)
	}
	if commit != nil {
		record.Set("reversalState", "applying")
	}
	run := func() error {
		if err := publish(filepath.Join(directory, id+suffix), record, nil); err != nil {
			return err
		}
		if commit != nil {
			return commit(id)
		}
		return nil
	}
	if commit != nil {
		return id, fixwrite.WithReversalLock(directory, id, run)
	}
	return id, run()
}

func outcomeFix(finding *jsv.Object, changes *[]any) *jsv.Object {
	fix := finding.Object("fix")
	if fix == nil {
		return nil
	}
	recorded := fix.Get("changes")
	if changes != nil {
		recorded = *changes
	}
	return jsv.NewObject(
		jsv.Member{Key: "note", Value: fix.Get("note")},
		jsv.Member{Key: "requiresReview", Value: fix.Get("requiresReview")},
		jsv.Member{Key: "safety", Value: fix.Get("safety")},
		jsv.Member{Key: "requiresExplicitSelection", Value: fix.Get("requiresExplicitSelection")},
		jsv.Member{Key: "changes", Value: recorded},
	)
}

// receiptFinding is a finding as a receipt records it: the finding and its edited lines, never other source.
func receiptFinding(finding *jsv.Object, checker string, changes *[]any) *jsv.Object {
	recorded := jsv.NewObject(jsv.Member{Key: "id", Value: finding.Get("id")})
	if own, ok := finding.String("checker"); ok {
		recorded.Set("checker", own)
	} else if checker != "" {
		recorded.Set("checker", checker)
	}
	for _, key := range []string{"ruleId", "file", "line", "column", "message", "related"} {
		recorded.Set(key, finding.Get(key))
	}
	if fix := outcomeFix(finding, changes); fix != nil {
		recorded.Set("fix", fix)
	}
	return recorded
}

type receiptGroups struct {
	applied, planned, manual, pendingReview, alreadyApplied, failed []any
	hasPlanned                                                      bool
}

type reversal struct {
	proof  *jsv.Object
	commit func(string) error
}

func changesOf(finding any) []any {
	object, _ := finding.(*jsv.Object)
	if object == nil || object.Object("fix") == nil {
		return nil
	}
	changes, _ := object.Object("fix").Array("changes")
	return changes
}

func changeInProject(root, directory string, change any) (bool, error) {
	object, _ := change.(*jsv.Object)
	if object == nil {
		return false, errors.New("an edit has no file")
	}
	file := object.Str("file")
	if !filepath.IsAbs(file) {
		file = filepath.Join(directory, file)
	}
	target, err := fixwrite.RealTarget(Resolve(file))
	return err == nil && Within(root, target), err
}

// keepInProject rejects a receipt whose applied or planned edits leave the project, and drops such edits from the
// findings left for review.
func keepInProject(root, directory string, groups receiptGroups) error {
	for _, finding := range slices.Concat(groups.applied, groups.planned) {
		for _, change := range changesOf(finding) {
			inside, err := changeInProject(root, directory, change)
			if err != nil {
				return err
			}
			if !inside {
				return errors.New("an edited file lies outside the initialized project")
			}
		}
	}
	for _, finding := range groups.pendingReview {
		changes := changesOf(finding)
		if changes == nil {
			continue
		}
		kept := []any{}
		for _, change := range changes {
			inside, err := changeInProject(root, directory, change)
			if err != nil {
				return err
			}
			if inside {
				kept = append(kept, change)
			}
		}
		finding.(*jsv.Object).Object("fix").Set("changes", kept)
	}
	return nil
}

// writeReceipt records a fix run. A failure only warns, unless the run must stay reversible.
func writeReceipt(history *Storage, directory string, groups receiptGroups, undo *reversal, warnings io.Writer) (string, error) {
	if history == nil || len(groups.applied) == 0 && len(groups.planned) == 0 {
		return "", nil
	}
	id, err := func() (string, error) {
		if err := keepInProject(history.Root, directory, groups); err != nil {
			return "", err
		}
		record := jsv.NewObject(
			jsv.Member{Key: "directory", Value: Resolve(directory)},
			jsv.Member{Key: "applied", Value: groups.applied},
		)
		if groups.hasPlanned {
			record.Set("planned", groups.planned)
		}
		record.Set("manual", groups.manual)
		record.Set("pendingReview", groups.pendingReview)
		record.Set("alreadyApplied", groups.alreadyApplied)
		record.Set("failed", groups.failed)
		var commit func(string) error
		if undo != nil {
			record.Set("reversal", undo.proof)
			commit = undo.commit
		}
		return writeRecord(history.Directory, ".json", record, commit)
	}()
	if err != nil && undo == nil {
		warn(warnings, "Fixes were applied, but Loadwise could not save their review history: "+err.Error())
		return "", nil
	}
	return id, err
}

// BulkResult is what a bulk `loadwise fix` run did with its findings.
type BulkResult struct{ Applied, Manual, PendingReview []*jsv.Object }

func pack(findings []*jsv.Object) []any {
	packed := []any{}
	for _, finding := range findings {
		packed = append(packed, receiptFinding(finding, "", nil))
	}
	return packed
}

// RecordBulk records a bulk fix and returns the run's ID, or "" when nothing was recorded. With updates (which may be
// empty but not nil) the run is reversible: its receipt is kept even where history is off, every failure is returned,
// and commit runs under the run's reversal lock after the receipt is published.
func RecordBulk(directory string, result BulkResult, updates []FileUpdate, commit func(runID string) error, warnings io.Writer) (string, error) {
	var history *Storage
	var undo *reversal
	if updates != nil {
		existing, err := Existing(directory, "")
		if err != nil {
			return "", err
		}
		if len(existing) > 0 {
			history = &existing[0]
		} else {
			suffix := ReversalOnlySuffix
			if IsAgentSession() {
				suffix = AgentOnlySuffix
			}
			created, err := Create(directory, suffix)
			if err != nil {
				return "", err
			}
			history = &created
		}
	} else if history = forFix(directory, warnings); history == nil {
		return "", nil
	}
	groups := receiptGroups{
		applied: pack(result.Applied), manual: pack(result.Manual), pendingReview: pack(result.PendingReview),
		alreadyApplied: []any{}, failed: []any{},
	}
	if updates != nil {
		proof, err := reversalProof(directory, updates)
		if err != nil {
			return "", err
		}
		undo = &reversal{proof, commit}
	}
	return writeReceipt(history, directory, groups, undo, warnings)
}

// CheckerRun collects what one checker's `--fix` run does, and records it when it finishes.
type CheckerRun struct {
	history          Storage
	directory        string
	checker          string
	warnings         io.Writer
	applied, planned []any
	hasPlanned       bool
	pending          *[]any
}

// NewCheckerRun returns nil while history is off, or for a fix that spans projects (project "").
func NewCheckerRun(project, directory, checker string, warnings io.Writer) *CheckerRun {
	if project == "" {
		return nil
	}
	history := forFix(project, warnings)
	if history == nil {
		return nil
	}
	return &CheckerRun{history: *history, directory: directory, checker: checker, warnings: warnings, applied: []any{}}
}

// Begin starts collecting the changes of the next finding; call the result with each change.
func (run *CheckerRun) Begin() func(change *jsv.Object) {
	collected := &[]any{}
	run.pending = collected
	return func(change *jsv.Object) { *collected = append(*collected, change) }
}

// Accept records finding as applied, with the changes collected since Begin.
func (run *CheckerRun) Accept(finding *jsv.Object) {
	run.applied = append(run.applied, receiptFinding(finding, run.checker, run.pending))
}

// Plan records finding as planned; nil changes keeps the finding's own.
func (run *CheckerRun) Plan(finding *jsv.Object, changes *[]any) {
	run.hasPlanned = true
	run.planned = append(run.planned, receiptFinding(finding, run.checker, changes))
}

func (run *CheckerRun) tagged(items []any) []any {
	tagged := []any{}
	for _, item := range items {
		outcome := jsv.NewObject()
		if id, ok := item.(string); ok {
			outcome.Set("id", id)
		} else if object, ok := item.(*jsv.Object); ok {
			outcome = object.Clone()
		}
		outcome.Set("checker", run.checker)
		tagged = append(tagged, outcome)
	}
	return tagged
}

// Finish writes the receipt. alreadyApplied and failed hold finding IDs or objects with one; findings not handled are
// left for review when they have a fix or deferred names them, else as manual.
func (run *CheckerRun) Finish(alreadyApplied, failed []any, findings []*jsv.Object, deferred map[*jsv.Object]bool) {
	if len(run.applied) == 0 && len(run.planned) == 0 {
		return
	}
	groups := receiptGroups{
		applied: run.applied, planned: run.planned, hasPlanned: run.hasPlanned, manual: []any{}, pendingReview: []any{},
		alreadyApplied: run.tagged(alreadyApplied), failed: run.tagged(failed),
	}
	handled := map[string]bool{}
	for _, group := range [][]any{groups.applied, groups.planned, groups.alreadyApplied, groups.failed} {
		for _, entry := range group {
			handled[templateText(entry.(*jsv.Object).Get("id"))] = true
		}
	}
	for _, finding := range findings {
		if handled[templateText(finding.Get("id"))] {
			continue
		}
		recorded := receiptFinding(finding, run.checker, nil)
		if jsv.Truthy(finding.Get("fix")) || deferred[finding] {
			groups.pendingReview = append(groups.pendingReview, recorded)
		} else {
			groups.manual = append(groups.manual, recorded)
		}
	}
	// Without a reversal to keep, writeReceipt only warns.
	_, _ = writeReceipt(&run.history, run.directory, groups, nil, run.warnings)
}

// locateReversal is the store and file name of the one receipt with this run ID.
func locateReversal(directory, runID string) (store, filename string, err error) {
	filename = runID + ".json"
	if !runFile.MatchString(filename) {
		return "", "", errors.New("Invalid fix run ID. Use the ID printed when the fix was recorded.")
	}
	histories, err := readable(directory)
	if err != nil {
		return "", "", err
	}
	var matches []string
	for _, history := range histories {
		_, err := observed.Lstat(filepath.Join(history.Directory, filename))
		if err == nil {
			matches = append(matches, history.Directory)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", "", err
		}
	}
	if len(matches) != 1 {
		return "", "", errors.New("No unique matching fix receipt in this project: " + runID)
	}
	return matches[0], filename, nil
}

// WithReversalLock runs run while this process holds the run's reversal lock, which the TypeScript CLI honors.
func WithReversalLock(directory, runID string, run func() error) error {
	store, _, err := locateReversal(directory, runID)
	if err != nil {
		return err
	}
	return fixwrite.WithReversalLock(store, runID, run)
}

// Reversal is one reversible receipt. State is "", "applying", "applied", "reversing" or "reversed".
type Reversal struct {
	Proof   jsv.Value
	State   string
	file    string
	store   string
	receipt *jsv.Object
}

func (undo *Reversal) assertCurrent() error {
	current, err := readReceipt(undo.store, undo.file)
	if err != nil {
		return err
	}
	if jsv.MustStringify(current, 0) != jsv.MustStringify(undo.receipt, 0) {
		return errors.New("This reversal receipt changed while processing it.")
	}
	return nil
}

// SetState records how far the reversal got, unless the receipt changed meanwhile.
func (undo *Reversal) SetState(state string) error {
	next := undo.receipt.Clone()
	next.Set("reversalState", state)
	err := publish(filepath.Join(undo.store, undo.file), next, undo.assertCurrent)
	if err == nil {
		undo.receipt = next
		undo.State = state
	}
	return err
}

// Discard removes the receipt of an apply that failed and restored every file.
func (undo *Reversal) Discard() error {
	err := undo.assertCurrent()
	if err == nil {
		err = os.Remove(filepath.Join(undo.store, undo.file))
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// ReadReversal reads the receipt of a reversible run of exactly this project directory. Call it under
// WithReversalLock.
func ReadReversal(directory, runID string) (*Reversal, error) {
	store, filename, err := locateReversal(directory, runID)
	if err != nil {
		return nil, err
	}
	receipt, err := readReceipt(store, filename)
	if err != nil {
		return nil, err
	}
	recorded := receipt.Str("directory")
	sameProject := false
	if filepath.IsAbs(recorded) && !strings.ContainsRune(recorded, 0) {
		theirs, err := fixwrite.RealTarget(recorded)
		if err != nil {
			return nil, err
		}
		ours, err := fixwrite.RealTarget(directory)
		if err != nil {
			return nil, err
		}
		sameProject = theirs == ours
	}
	if !sameProject {
		return nil, errors.New("This fix receipt belongs to a different project directory.")
	}
	applied, _ := receipt.Array("applied")
	failed, hasFailed := receipt.Array("failed")
	if len(applied) == 0 || !hasFailed || len(failed) != 0 || !jsv.Truthy(receipt.Get("reversal")) {
		return nil, errors.New("This incomplete or legacy receipt has no reversible evidence.")
	}
	state := receipt.Str("reversalState")
	if state == "reversed" {
		return nil, errors.New("This fix run has already been reversed.")
	}
	return &Reversal{Proof: receipt.Get("reversal"), State: state, file: filename, store: store, receipt: receipt}, nil
}
