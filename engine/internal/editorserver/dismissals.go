package editorserver

// Dismissed findings live in .loadwise/dismissed.json at the workspace folder root, never in the user's code. A finding
// is matched by file, rule and the trimmed text of its flagged line. An entry without line text hides the rule for the
// whole file. Paths are stored relative to the folder, so the file can be shared through version control.
//
// A scan's own reading of the file (finish.Dismissals) keeps every finding for the editor; this store is the editor's
// side of it: asking, adding and removing.

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

type dismissalEntry struct {
	file, ruleID         string
	lineText, occurrence *string
}

func (e dismissalEntry) MarshalJSON() ([]byte, error) {
	members := map[string]any{"file": e.file, "ruleId": e.ruleID}
	if e.lineText != nil {
		members["lineText"] = *e.lineText
	}
	if e.occurrence != nil {
		members["occurrence"] = *e.occurrence
	}
	return jsonMarshal(members)
}

const (
	maxDismissalBytes = 4 * 1024 * 1024
	// A real source line never contains a newline, so older clients cannot mistake an occurrence-specific dismissal
	// for every statement with the same text.
	occurrenceMarker = "\nloadwise-occurrence:"
)

var dismissalsPath = filepath.Join(".loadwise", "dismissed.json")

func orAbsent(value *string) string {
	if value == nil {
		return "-"
	}
	return "+" + *value
}

func (e dismissalEntry) key() string {
	return jskit.ToLowerCase(e.file) + "\x00" + e.ruleID + "\x00" + orAbsent(e.lineText) + "\x00" + orAbsent(e.occurrence)
}

func dismissalIndex(entries []dismissalEntry) func(dismissalEntry) bool {
	paths := map[string][]string{}
	for _, entry := range entries {
		paths[entry.key()] = append(paths[entry.key()], entry.file)
	}
	return func(entry dismissalEntry) bool {
		files := paths[entry.key()]
		if slices.Contains(files, entry.file) {
			return true
		}
		return slices.ContainsFunc(files, func(file string) bool { return samePathSpelling(file, entry.file) })
	}
}

func storedEntry(root string, value any) (dismissalEntry, bool) {
	stored, ok := value.(map[string]any)
	if !ok {
		return dismissalEntry{}, false
	}
	file, hasFile := stored["file"].(string)
	ruleID, hasRule := stored["ruleId"].(string)
	if !hasFile || !hasRule || file == "" || ruleID == "" || strings.ContainsRune(file, 0) {
		return dismissalEntry{}, false
	}
	absolute, contained := insideRoot(root, file, false)
	if !contained {
		return dismissalEntry{}, false
	}
	entry := dismissalEntry{file: absolute, ruleID: ruleID}
	if value, present := stored["lineText"]; present {
		text, ok := value.(string)
		if !ok {
			return dismissalEntry{}, false
		}
		if marker := strings.LastIndex(text, occurrenceMarker); marker >= 0 {
			occurrence := text[marker+len(occurrenceMarker):]
			if occurrence == "" {
				return dismissalEntry{}, false
			}
			text = text[:marker]
			entry.occurrence = &occurrence
		}
		entry.lineText = &text
	}
	if value, present := stored["occurrence"]; present {
		occurrence, ok := value.(string)
		if entry.lineText == nil || !ok || occurrence == "" {
			return dismissalEntry{}, false
		}
		entry.occurrence = &occurrence
	}
	return entry, true
}

// storedDismissals is the saved entries, or why the file cannot be read; such a file is never overwritten.
type storedDismissals struct {
	entries []dismissalEntry
	problem string
}

// A variable, so that a test can grow the file between this and the read.
var dismissalStat = (*os.File).Stat

func readDismissalFile(filename, root string) storedDismissals {
	unreadable := func(err error) storedDismissals {
		if errors.Is(err, fs.ErrNotExist) {
			return storedDismissals{}
		}
		return storedDismissals{problem: "cannot be read: " + err.Error()}
	}
	file, err := observed.OpenNonBlocking(filename)
	if err != nil {
		return unreadable(err)
	}
	defer file.Close()
	info, err := dismissalStat(file)
	if err != nil {
		return unreadable(err)
	}
	if !info.Mode().IsRegular() {
		return storedDismissals{problem: "must be a regular file"}
	}
	tooLarge := storedDismissals{problem: "is larger than " + strconv.Itoa(maxDismissalBytes/1024/1024) + " MB"}
	if info.Size() > maxDismissalBytes {
		return tooLarge
	}
	contents, err := io.ReadAll(io.LimitReader(file, maxDismissalBytes+1))
	if err != nil {
		return unreadable(err)
	}
	if len(contents) > maxDismissalBytes {
		return tooLarge
	}
	// Windows editors may save the hand-editable file with a byte order mark.
	var stored any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(string(contents), byteOrderMark)), &stored); err != nil {
		return unreadable(err)
	}
	items, ok := stored.([]any)
	if !ok {
		return storedDismissals{problem: "does not hold a list of dismissals"}
	}
	entries := []dismissalEntry{}
	for _, item := range items {
		entry, ok := storedEntry(root, item)
		if !ok {
			return storedDismissals{problem: "has an invalid dismissal at entry " + strconv.Itoa(len(entries)+1)}
		}
		entries = append(entries, entry)
	}
	return storedDismissals{entries: entries}
}

type savedEntry struct {
	File     string  `json:"file"`
	RuleID   string  `json:"ruleId"`
	LineText *string `json:"lineText,omitempty"`
}

func serializeDismissals(root string, entries []dismissalEntry) (string, error) {
	stored := []savedEntry{}
	for _, entry := range entries {
		saved := savedEntry{File: relativePosix(root, entry.file), RuleID: entry.ruleID, LineText: entry.lineText}
		if entry.lineText != nil && entry.occurrence != nil && *entry.occurrence != "" {
			joined := *entry.lineText + occurrenceMarker + *entry.occurrence
			saved.LineText = &joined
		}
		stored = append(stored, saved)
	}
	var output strings.Builder
	encoder := json.NewEncoder(&output)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(stored); err != nil {
		return "", err
	}
	return output.String(), nil
}

type dismissals struct {
	root, filename string
	current        []dismissalEntry
	matches        func(dismissalEntry) bool
	// generation counts replacements, so that a watcher read overtaken by a write is dropped.
	generation int
	onProblem  func(string)
}

func newDismissals(root string, onProblem func(string)) *dismissals {
	store := &dismissals{root: root, filename: filepath.Join(root, dismissalsPath), onProblem: onProblem}
	store.replace(nil)
	store.reload()
	return store
}

func (d *dismissals) replace(entries []dismissalEntry) {
	d.current, d.matches = entries, dismissalIndex(entries)
	d.generation++
}

func (d *dismissals) describe(problem string) string {
	return toPosix(dismissalsPath) + " in " + d.root + " " + problem + "."
}

// apply takes what was read: a broken file cannot suppress a finding, including an earlier decision.
func (d *dismissals) apply(stored storedDismissals) {
	d.replace(stored.entries)
	if stored.problem != "" {
		d.onProblem(d.describe(stored.problem))
	}
}

func (d *dismissals) reload() { d.apply(readDismissalFile(d.filename, d.root)) }

func (d *dismissals) has(entry dismissalEntry) bool {
	if !finish.CanDismiss(entry.ruleID) {
		return false
	}
	if d.matches(entry) || d.matches(dismissalEntry{file: entry.file, ruleID: entry.ruleID}) {
		return true
	}
	// Older line-only entries are safe only when exactly one finding currently matches.
	if entry.occurrence == nil || *entry.occurrence != "1/1" {
		return false
	}
	entry.occurrence = nil
	return d.matches(entry)
}

var retryDelays = []time.Duration{10, 20, 40, 80, 160, 320}

// write saves transform of the latest saved entries under the file's reversal lock and returns them. It runs off the
// loop, and reads only what never changes about the store.
func (d *dismissals) write(transform func([]dismissalEntry) []dismissalEntry) ([]dismissalEntry, error) {
	// Resolve the directory only. Following a linked dismissal file could replace another workspace file.
	directory, err := fixwrite.RealTarget(filepath.Dir(d.filename))
	if err != nil {
		return nil, err
	}
	target := filepath.Join(directory, filepath.Base(d.filename))
	root, err := fixwrite.RealTarget(d.root)
	if err != nil {
		return nil, err
	}
	if !insideOrEqual(root, target) {
		return nil, errors.New(d.describe("resolves outside the workspace folder") + " Nothing was written.")
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o777); err != nil {
		return nil, err
	}
	var saved []dismissalEntry
	write := func() error {
		if fixwrite.IsLink(target) {
			return errors.New(d.describe("is a symbolic link") + " Nothing was written.")
		}
		// Older editors left no PID, so an existing legacy lock cannot be safely reclaimed.
		legacy := target + ".lock"
		if _, err := observed.Lstat(legacy); err == nil {
			return &legacyLock{legacy}
		}
		stored := readDismissalFile(target, d.root)
		if stored.problem != "" {
			return errors.New(d.describe(stored.problem) + " Fix or remove it, then try again; it was left unchanged.")
		}
		entries := transform(stored.entries)
		text, err := serializeDismissals(d.root, entries)
		if err != nil {
			return err
		}
		// One rename only: a retry has to start from the latest saved entries, which another writer may have changed.
		attempted := false
		renameOnce := func() error {
			if attempted {
				return errStoreBusy
			}
			attempted = true
			return nil
		}
		if err := fixwrite.WriteResolvedFileAtomic(target, text, renameOnce); err != nil {
			return err
		}
		saved = entries
		return nil
	}
	// The claim is released before waiting: a competing writer may publish while this one sleeps.
	for attempt := 0; ; attempt++ {
		err := fixwrite.WithReversalLock(filepath.Dir(target), filepath.Base(target), write)
		if err == nil {
			return saved, nil
		}
		var busy *fixwrite.ClaimBusyError
		var old *legacyLock
		claimed := errors.As(err, &busy) || errors.As(err, &old)
		if !claimed && !errors.Is(err, errStoreBusy) && !transientWriteError(err) {
			return nil, err
		}
		if attempt >= len(retryDelays) {
			if !claimed {
				return nil, err
			}
			return nil, errors.New("Retry after the other editor finishes. " + err.Error())
		}
		wait := retryDelays[attempt] * time.Millisecond
		time.Sleep(wait + rand.N(wait))
	}
}

var errStoreBusy = errors.New("another program is holding the dismissal file open")

// transientWriteError is an error Windows gives while a scanner or another program has a file open.
func transientWriteError(err error) bool {
	code := system.ErrorCode(err)
	return code == "EPERM" || code == "EACCES" || code == "EBUSY"
}

func addDismissal(entry dismissalEntry) func([]dismissalEntry) []dismissalEntry {
	matches := dismissalIndex([]dismissalEntry{entry})
	return func(entries []dismissalEntry) []dismissalEntry {
		if slices.ContainsFunc(entries, matches) {
			return entries
		}
		return append(entries, entry)
	}
}

func removeDismissals(removed []dismissalEntry) func([]dismissalEntry) []dismissalEntry {
	matches := dismissalIndex(removed)
	return func(entries []dismissalEntry) []dismissalEntry { return slices.DeleteFunc(entries, matches) }
}

// legacyLock is the lock of an older editor, waited for like a busy claim.
type legacyLock struct{ path string }

func (lock *legacyLock) Error() string {
	return "If all editors are closed, remove the old dismissal lock at " + lock.path + "."
}
