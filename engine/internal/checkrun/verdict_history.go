package checkrun

import (
	"encoding/json"
	"errors"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The ownership checks of lib/shared/fix/history-store.ts: history another user could have written holds nothing
// back.

// trustedHistoryFolders is storageAt's check of the state base, and privateEntry of the two Loadwise folders in it.
// A missing folder means there is no history.
func trustedHistoryFolders(base string) bool {
	info, err := observed.Lstat(base)
	if err != nil || !info.IsDir() || !userStateDirectory(info) {
		return false
	}
	folder := base
	for _, part := range []string{"loadwise", "review-history"} {
		folder = filepath.Join(folder, part)
		info, err := observed.Lstat(folder)
		if err != nil || !info.IsDir() || !privateEntry(info) {
			return false
		}
	}
	return true
}

// privateEntry is privateEntry of history-store.ts.
func privateEntry(info os.FileInfo) bool {
	return info.Mode()&os.ModeSymlink == 0 && privateDirectory(info)
}

type reviewRecord struct {
	name string
	root string
	raw  []byte
}

// outcomes are the record's decisions; an entry of another shape decides nothing.
func (record reviewRecord) outcomes() []reviewOutcome {
	var receipt struct {
		Outcomes json.RawMessage `json:"outcomes"`
	}
	var entries []json.RawMessage
	if json.Unmarshal(record.raw, &receipt) != nil || json.Unmarshal(receipt.Outcomes, &entries) != nil {
		return nil
	}
	outcomes := make([]reviewOutcome, 0, len(entries))
	for _, entry := range entries {
		var outcome reviewOutcome
		if json.Unmarshal(entry, &outcome) == nil {
			outcomes = append(outcomes, outcome)
		}
	}
	return outcomes
}

// readReviewRecords is storedRecords over each history, oldest first. A damaged history is skipped whole, as
// mergedReviewOutcomes of remembered-verdicts.ts does, so its verdicts leave findings visible.
func readReviewRecords(histories []historyStorage) []reviewRecord {
	var records []reviewRecord
	for _, history := range histories {
		if stored, err := readHistoryRecords(history); err == nil {
			records = append(records, stored...)
		}
	}
	slices.SortStableFunc(records, func(left, right reviewRecord) int { return strings.Compare(left.name, right.name) })
	return records
}

var errDamagedHistory = errors.New("damaged review history")

func readHistoryRecords(history historyStorage) ([]reviewRecord, error) {
	directory := history.directory
	entries, err := observed.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	var records []reviewRecord
	for _, entry := range entries {
		if !reviewFilePattern.MatchString(entry.Name()) {
			continue
		}
		raw, err := readReceipt(filepath.Join(directory, entry.Name()))
		if err != nil {
			return nil, err
		}
		records = append(records, reviewRecord{name: entry.Name(), root: history.root, raw: raw})
	}
	return records, nil
}

// readReceipt is readReceipt of history-store.ts: a private, regular file with one name, holding a JSON object.
func readReceipt(file string) ([]byte, error) {
	info, err := observed.Lstat(file)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !privateEntry(info) {
		return nil, errDamagedHistory
	}
	if links, err := linkCount(file); err != nil || links != 1 {
		return nil, errDamagedHistory
	}
	raw, err := observed.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil || object == nil {
		return nil, errDamagedHistory
	}
	return raw, nil
}
