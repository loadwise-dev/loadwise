package plan

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
)

// schemaToolingRecords is what the programs of a scan recorded about schema tooling.
type schemaToolingRecords struct {
	uses      []perfanalysis.ProgramFileUses
	functions *jskit.Map[string, *jskit.Set[string]]
}

// addSchemaTooling keeps what a program recorded about schema tooling, for the reasons finishScan clears.
func (run *sourceRun) addSchemaTooling(outcome *finishedOutcome) {
	for _, encoded := range outcome.schemaUses {
		var file string
		var names []json.RawMessage
		decodePair(encoded, &file, &names)
		use := perfanalysis.ProgramFileUses{File: run.resolvedKey(file)}
		for _, entry := range names {
			var count perfanalysis.NameCount
			decodePair(entry, &count.Name, &count.Count)
			use.Names = append(use.Names, count)
		}
		run.merged.schemaTooling.uses = append(run.merged.schemaTooling.uses, use)
	}
	if run.merged.schemaTooling.functions == nil {
		run.merged.schemaTooling.functions = jskit.NewMap[string, *jskit.Set[string]]()
	}
	for _, encoded := range outcome.toolingFunctions {
		var file string
		var names []string
		decodePair(encoded, &file, &names)
		known, ok := run.merged.schemaTooling.functions.Get(file)
		if !ok {
			known = jskit.NewSet[string]()
			run.merged.schemaTooling.functions.Set(file, known)
		}
		for _, name := range names {
			known.Add(name)
		}
	}
}

// decodePair reads a [first, second] tuple of an engine outcome.
func decodePair(encoded json.RawMessage, first, second any) {
	pair := []any{first, second}
	if err := json.Unmarshal(encoded, &pair); err != nil {
		stopUnsupported("an engine outcome record does not read: %v", err)
	}
}

// clearSharedSchemaToolingReasons is schemaTooling.clear of projects.ts.
func (run *sourceRun) clearSharedSchemaToolingReasons(findings []*rule.Finding) {
	tracker := perfanalysis.SchemaToolingTracker(run.tracksSchemaTooling, run.resolvedKey)
	tracker.AddUses(run.merged.schemaTooling.uses)
	tracker.Clear(findings, run.merged.schemaTooling.functions)
}
