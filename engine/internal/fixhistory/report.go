package fixhistory

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// UsageError is a mistake in what was asked, not a fault of the store.
type UsageError string

func (message UsageError) Error() string { return string(message) }

// Checker is one of the checkers history can be filtered by.
type Checker struct{ Name, JSONKey string }

var checkers = []Checker{
	{"perf", "performance"},
	{"rel", "reliability"},
	{"maint", "maintainability"},
	{"sec", "security"},
	{"a11y", "accessibility"},
}

var outcomeGroups = []string{"applied", "planned", "manual", "pendingReview", "alreadyApplied", "failed"}

// selectedCheckers reads `agent history`'s arguments. History always prints JSON, so --json is accepted as a no-op.
func selectedCheckers(args []string) (map[string]bool, error) {
	var names []string
	for _, arg := range args {
		if arg != "--json" {
			names = append(names, arg)
		}
	}
	for _, name := range names {
		if strings.HasPrefix(name, "-") {
			return nil, UsageError("Unknown option in agent history: " + name)
		}
	}
	selected := map[string]bool{}
	for _, list := range names {
		for name := range strings.SplitSeq(list, ",") {
			index := slices.IndexFunc(checkers, func(checker Checker) bool {
				return checker.Name == name || checker.JSONKey == name
			})
			if index < 0 {
				return nil, UsageError("Unknown checker in agent history: " + name)
			}
			selected[checkers[index].Name] = true
		}
	}
	return selected, nil
}

func recording(project string) ([]Storage, error) {
	optedIn, err := Existing(project, "")
	if err != nil {
		return nil, err
	}
	agentOnly, err := Existing(project, AgentOnlySuffix)
	return append(optedIn, agentOnly...), err
}

func readable(project string) ([]Storage, error) {
	histories, err := recording(project)
	if err != nil {
		return nil, err
	}
	reversalOnly, err := Existing(project, ReversalOnlySuffix)
	return append(histories, reversalOnly...), err
}

// publicRecord drops a receipt's reversal proof and names the run it can be reversed by.
func publicRecord(stored storedRecord) *jsv.Object {
	record := stored.record
	if !runFile.MatchString(stored.name) || !jsv.Truthy(record.Get("reversal")) {
		return record
	}
	record.Delete("reversal")
	record.Set("reversalId", strings.TrimSuffix(stored.name, ".json"))
	if record.Str("reversalState") == "applying" && jsv.Truthy(record.Get("applied")) {
		record.Set("planned", record.Get("applied"))
		record.Set("applied", []any{})
	}
	return record
}

// selectOutcomes keeps the selected checkers' findings, and reports whether any are left.
func selectOutcomes(run *jsv.Object, selected map[string]bool) bool {
	if len(selected) == 0 {
		return true
	}
	left := false
	for _, group := range outcomeGroups {
		if group == "planned" && !jsv.Truthy(run.Get(group)) {
			continue
		}
		findings, _ := run.Array(group)
		kept := []any{}
		for _, finding := range findings {
			object, ok := finding.(*jsv.Object)
			if !ok {
				continue
			}
			if checker, ok := object.String("checker"); ok && selected[checker] {
				kept = append(kept, object)
			}
		}
		run.Set(group, kept)
		left = left || len(kept) > 0
	}
	return left
}

func templateText(value jsv.Value) string {
	if text, ok := value.(string); ok {
		return text
	}
	if jsv.IsUndefined(value) {
		return "undefined"
	}
	return jsv.MustStringify(value, 0)
}

func recordOutcomes(record *jsv.Object) []*jsv.Object {
	entries, _ := record.Array("outcomes")
	var outcomes []*jsv.Object
	for _, entry := range entries {
		if outcome, ok := entry.(*jsv.Object); ok {
			outcomes = append(outcomes, outcome)
		}
	}
	return outcomes
}

// ReviewKey identifies one reviewed finding. RootFile is empty for legacy
// decisions and for outcomes without a source anchor.
type ReviewKey struct{ Checker, ID, RootFile string }

func keyOfReview(outcome *jsv.Object) ReviewKey {
	return ReviewKey{templateText(outcome.Get("checker")), templateText(outcome.Get("id")), outcome.Str("rootFile")}
}

// ReviewPath rebases older package-local anchors like verdict replay does.
func ReviewPath(file, from, to string) (string, error) {
	if file == "" || from == to {
		return file, nil
	}
	relative, err := filepath.Rel(to, filepath.Join(from, file))
	return filepath.ToSlash(relative), err
}

// LatestByReviewKey returns the last decision per finding in first-seen order.
// Fold an unanchored decision into a file only when the checker/id has a single path.
func LatestByReviewKey[T any](outcomes []T, keyOf func(T) ReviewKey) []T {
	uniqueFile := map[[2]string]string{}
	for _, outcome := range outcomes {
		key := keyOf(outcome)
		if key.RootFile == "" {
			continue
		}
		identity := [2]string{key.Checker, key.ID}
		if previous, seen := uniqueFile[identity]; !seen {
			uniqueFile[identity] = key.RootFile
		} else if previous != key.RootFile {
			uniqueFile[identity] = ""
		}
	}
	var latest []T
	positions := map[ReviewKey]int{}
	for _, outcome := range outcomes {
		key := keyOf(outcome)
		if key.RootFile == "" {
			key.RootFile = uniqueFile[[2]string{key.Checker, key.ID}]
		}
		if at, seen := positions[key]; seen {
			latest[at] = outcome
			continue
		}
		positions[key] = len(latest)
		latest = append(latest, outcome)
	}
	return latest
}

func latestReviews(histories []Storage) ([]*jsv.Object, error) {
	records, err := storedRecords(histories, reviewFile)
	if err != nil {
		return nil, err
	}
	var outcomes []*jsv.Object
	for _, stored := range records {
		for _, outcome := range recordOutcomes(stored.record) {
			outcomes = append(outcomes, outcome)
			file := outcome.Str("rootFile")
			if file == "" || stored.root == histories[0].Root {
				continue
			}
			relative, err := ReviewPath(file, stored.root, histories[0].Root)
			if err != nil {
				return nil, err
			}
			outcome.Set("rootFile", relative)
		}
	}
	return LatestByReviewKey(outcomes, keyOfReview), nil
}

// Report is what `agent history` prints. History is on after an opt-in or in an agent session; receipts of one-off
// `fix --record-reversal` runs are listed while it is off, so an interrupted apply keeps a findable run ID.
func Report(project string, args []string) (*jsv.Object, error) {
	selected, err := selectedCheckers(args)
	if err != nil {
		return nil, err
	}
	recorded, err := recording(project)
	if err != nil {
		return nil, err
	}
	histories, err := readable(project)
	if err != nil {
		return nil, err
	}
	records, err := storedRecords(histories, runFile)
	if err != nil {
		return nil, err
	}
	runs := []any{}
	for _, stored := range records {
		if run := publicRecord(stored); selectOutcomes(run, selected) {
			runs = append(runs, run)
		}
	}
	latest, err := latestReviews(histories)
	if err != nil {
		return nil, err
	}
	reviews := []any{}
	for _, outcome := range latest {
		if len(selected) > 0 && !selected[outcome.Str("checker")] {
			continue
		}
		if file := outcome.Str("rootFile"); file != "" && outcome.Str("file") != "" {
			if relative, err := ReviewPath(file, histories[0].Root, project); err == nil {
				outcome.Set("file", relative)
			}
		}
		reviews = append(reviews, outcome)
	}
	return jsv.NewObject(
		jsv.Member{Key: "enabled", Value: len(recorded) > 0 || IsAgentSession()},
		jsv.Member{Key: "runs", Value: runs},
		jsv.Member{Key: "reviews", Value: reviews},
	), nil
}

// Selection narrows which remembered decisions Forget removes; a nil field selects everything.
type Selection struct{ Rule, File, ID *string }

func differs(outcome *jsv.Object, key string, wanted *string) bool {
	if wanted == nil {
		return false
	}
	value, ok := outcome.String(key)
	return !ok || value != *wanted
}

func forgets(outcome *jsv.Object, selection Selection, rootFile *string) bool {
	status := outcome.Str("status")
	if status != "false-positive" && status != "intentional" {
		return false
	}
	return !differs(outcome, "ruleId", selection.Rule) && !differs(outcome, "id", selection.ID) &&
		!differs(outcome, "rootFile", rootFile)
}

// publish replaces a record so a reader sees the old text or the new, never half of it.
func publish(file string, record *jsv.Object, assertCurrent func() error) (err error) {
	temporary := fixwrite.TemporarySibling(file)
	handle, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if removal := os.Remove(temporary); err == nil && removal != nil && !errors.Is(removal, os.ErrNotExist) {
			err = removal
		}
	}()
	_, err = handle.WriteString(jsv.MustStringify(record, 0))
	if err == nil {
		err = handle.Sync()
	}
	if closing := handle.Close(); err == nil {
		err = closing
	}
	if err != nil {
		return err
	}
	return fixwrite.RenameWithRetry(temporary, file, assertCurrent)
}

// forgetIn removes the selected decisions from one record file and returns how many there were.
func forgetIn(directory, name string, selection Selection, rootFile *string) (int, error) {
	record, err := readReceipt(directory, name)
	if err != nil {
		return 0, err
	}
	entries, _ := record.Array("outcomes")
	kept := []any{}
	for _, entry := range entries {
		if outcome, ok := entry.(*jsv.Object); !ok || !forgets(outcome, selection, rootFile) {
			kept = append(kept, entry)
		}
	}
	dropped := len(entries) - len(kept)
	if dropped == 0 {
		return 0, nil
	}
	file := filepath.Join(directory, name)
	if len(kept) > 0 {
		record.Set("outcomes", kept)
		return dropped, publish(file, record, nil)
	}
	if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
		return dropped, err
	}
	return dropped, nil
}

// Forget removes remembered false-positive and intentional decisions so their findings return on the next scan, and
// returns how many were removed.
func Forget(project string, selection Selection) (int, error) {
	// An empty selector is a mistake, never "everything": omit the option to widen the selection.
	for _, selector := range []*string{selection.Rule, selection.File, selection.ID} {
		if selector != nil && strings.TrimSpace(*selector) == "" {
			return 0, UsageError("Selectors for forgetting verdicts cannot be empty.")
		}
	}
	selected := ""
	if selection.File != nil {
		path := *selection.File
		if !filepath.IsAbs(path) {
			path = filepath.Join(project, path)
		}
		target, err := fixwrite.RealTarget(Resolve(path))
		if err != nil {
			return 0, err
		}
		selected = target
	}
	histories, err := readable(project)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, history := range histories {
		var rootFile *string
		if selection.File != nil {
			relative, err := filepath.Rel(history.Root, selected)
			if err != nil {
				relative = selected
			}
			posix := system.ToPosixPath(relative)
			rootFile = &posix
		}
		names, err := matchingFiles(history.Directory, reviewFile)
		if err != nil {
			return 0, err
		}
		for _, name := range names {
			dropped, err := forgetIn(history.Directory, name, selection, rootFile)
			if err != nil {
				return 0, err
			}
			removed += dropped
		}
	}
	return removed, nil
}
