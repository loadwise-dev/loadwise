package checkrun

// What the `loadwise agent` commands read of the saved verdicts a scan replays, so both use one reader and one hash.

import (
	"os"
	"runtime"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
)

// SavedOutcome is one review decision of a stored receipt.
type SavedOutcome struct {
	ID, Checker, RuleID, RootFile, Status, Evidence string
	Line                                            *int
	HistoryRoot                                     string `json:"-"`
}

func savedOutcome(outcome *reviewOutcome, historyRoot string) SavedOutcome {
	return SavedOutcome{
		ID: outcome.ID, Checker: outcome.Checker, RuleID: outcome.RuleID,
		RootFile: outcome.RootFile, HistoryRoot: historyRoot, Line: outcome.Line,
		Status: outcome.Status, Evidence: outcome.Evidence,
	}
}

func hostVerdictGuard() *verdictGuard {
	flavor := nodepath.Posix
	if runtime.GOOS == "windows" {
		flavor = nodepath.Win32
	}
	return newVerdictGuard(os.Getenv, flavor)
}

// ActiveVerdicts is the decisions that hold findings back in the project right now, grouped by rule and file.
func ActiveVerdicts(project string) []SavedOutcome {
	guard := hostVerdictGuard()
	if guard.noStore {
		return nil
	}
	var active []SavedOutcome
	for _, store := range loadVerdictStores(guard.readableHistory(project)) {
		files := make([]string, 0, len(store.byFile))
		for file := range store.byFile {
			files = append(files, file)
		}
		slices.Sort(files)
		for _, file := range files {
			for _, outcome := range store.byFile[file] {
				active = append(active, savedOutcome(outcome, store.root))
			}
		}
	}
	return active
}

// RecordedVerdicts is every stored decision of the project, oldest first.
func RecordedVerdicts(project string) []SavedOutcome {
	guard := hostVerdictGuard()
	if guard.noStore {
		return nil
	}
	var recorded []SavedOutcome
	histories := guard.readableHistory(project)
	for _, record := range readReviewRecords(histories) {
		for _, outcome := range record.outcomes() {
			file, err := fixhistory.ReviewPath(outcome.RootFile, record.root, histories[0].root)
			if err != nil {
				continue
			}
			outcome.RootFile = file
			recorded = append(recorded, savedOutcome(&outcome, histories[0].root))
		}
	}
	return recorded
}

// VerdictLookup answers the reason a saved verdict holds a finding back, or "". findings are all that will be asked
// about, with files relative to fileBase.
func VerdictLookup(fileBase string, findings []*jsv.Object) func(finding *jsv.Object) string {
	if lookup := hostVerdictGuard().remembered(fileBase, findings...); lookup != nil {
		return lookup
	}
	return func(*jsv.Object) string { return "" }
}

// VerdictReasonPrefix starts the contextual reason of a finding a saved verdict holds back.
const VerdictReasonPrefix = verdictReasonPrefix

// HashVerdictLine is the hash a saved verdict knows its flagged line by.
func HashVerdictLine(text string) string { return hashVerdictLine(text) }

// Verification is how to check the fact a finding reports.
func Verification(finding *jsv.Object) string { return verification(finding) }
