// Port of lib/performance/parallel/program-merge.ts.
package parallel

import (
	"encoding/json"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// pendingProgram is a planned program waiting for a thread, with what the serial scan would have known when it
// reached it.
type pendingProgram struct {
	Job programJob
	// Merges says whether its findings merge by location with other programs' findings.
	Merges bool
	// SkipOffset is how many files the scan had skipped when it planned the program; its own skips go after those.
	SkipOffset int
}

// mergeTargets is the scan state a program's outcome lands in.
type mergeTargets struct {
	Scanned            *jskit.Set[string]
	UnresolvedPackages *jskit.Set[string]
	SkippedFiles       *[]model.SkippedFile
	// AnalyzerSkips is nil when undefined.
	AnalyzerSkips model.AnalyzerSkips
	SchemaTooling interface{ AddUses(uses []json.RawMessage) }
	Emails        interface {
		AddRoutes(routes []json.RawMessage)
	}
	AddFinding func(finding *rule.Finding, merges bool)
}

// isAnalyzerSkipList is `analyzerSkipLists.has(key)`, the keys of AnalyzerSkips.
func isAnalyzerSkipList(key string) bool {
	switch key {
	case "performance", "reliability", "maintainability", "security", "accessibility", "standaloneReliability":
		return true
	}
	return false
}

// mergeOutcome, replayThreadOutput and settleProgram stay in Node: they change the CLI's own scan state (the skipped
// file records and flow-skip counts of coverage-notes.ts and flow-skips.ts, the schema inventory, the taint and model
// usage totals, the scan cache's read lists) and print to its stderr, and they apply replies of the engine in serial
// order as lib/performance/engine/go-engine.ts does. TODO(F-scan-program): Node receives per job the outcome, the
// plans, the stderr lines and the job's inputs (protocol.Reply) and keeps these three functions.
