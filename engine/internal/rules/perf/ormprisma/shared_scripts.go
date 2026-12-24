package ormprisma

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

const partialCoverageReason = "This script runs on several database engines, and the covering index does not exist on all of them."

// indexSite identifies one declaration. A script that names no engine is replayed once for each engine, so its indexes
// appear in several histories.
type indexSite struct {
	file, table, label string
	at                 int
}

func siteOf(index comparableIndex) indexSite {
	return indexSite{index.file, index.table, indexLabel(index), index.at}
}

// sharedIndexes reports a declaration once, however many histories replay it.
type sharedIndexes struct {
	live, found map[indexSite][]string
	findings    map[indexSite]*rule.Finding
}

func histories(declarations []model.LiveIndex) sharedIndexes {
	live := make(map[indexSite][]string, len(declarations))
	for _, declaration := range declarations {
		addHistory(live, migrationIndex(declaration))
	}
	return sharedIndexes{live: live, found: map[indexSite][]string{}, findings: map[indexSite]*rule.Finding{}}
}

// addHistory tells whether another history already holds the declaration. One statement can declare the same unnamed
// constraint twice, which stays within its history.
func addHistory(sites map[indexSite][]string, index comparableIndex) bool {
	site := siteOf(index)
	seen := sites[site]
	if slices.Contains(seen, index.history) {
		return false
	}
	sites[site] = append(seen, index.history)
	return len(seen) > 0
}

// Dropping an index from a shared script also drops it where nothing replaces it.
func (shared sharedIndexes) explainPartialCoverage() {
	for site, finding := range shared.findings {
		if len(shared.found[site]) < len(shared.live[site]) {
			finding.Set("contextualReason", partialCoverageReason)
		}
	}
}
