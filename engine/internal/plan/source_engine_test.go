package plan

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

func TestJoinPartsPreservesProgramRecords(t *testing.T) {
	uses := []json.RawMessage{json.RawMessage(`["shared.ts",[["emit",1]]]`)}
	functions := []json.RawMessage{
		json.RawMessage(`["shared.ts",["emit"]]`),
		json.RawMessage(`["other.ts",["write"]]`),
	}
	joined := joinParts([]*finishedOutcome{
		{schemaUses: uses, toolingFunctions: functions[:1], taintTotals: taintTotals{CallDepth: 1}},
		{toolingFunctions: functions[1:], taintTotals: taintTotals{CallDepth: 2, HelperSize: 1, CallSiteCap: 4}},
	})
	if !reflect.DeepEqual(joined.schemaUses, uses) || !reflect.DeepEqual(joined.toolingFunctions, functions) {
		t.Errorf("lost schema records: %s %s", joined.schemaUses, joined.toolingFunctions)
	}
	if joined.taintTotals != (taintTotals{CallDepth: 3, HelperSize: 1, CallSiteCap: 4}) {
		t.Errorf("lost counters: %+v", joined.taintTotals)
	}
}

func TestAdjacentSplitPrograms(t *testing.T) {
	first, second := largeJob(), largeJob()
	second.index, second.config = 8, "/other/tsconfig.json"
	jobs := []*programJob{first, second, {index: 9}, {index: 10}}
	planned, _ := planGoPrograms(jobs, concurrency{workers: 4}, []string{performancePillar}, Resources{CPUs: 4, FreeMemoryBytes: 16 << 30})
	if len(planned) != 6 {
		t.Fatalf("expected two pairs of parts and two intact jobs, got %d", len(planned))
	}
	finished := map[int]*finishedOutcome{}
	for _, part := range planned {
		finished[part.index] = &finishedOutcome{scanned: []string{part.config}}
	}
	results := joinPlannedOutcomes(jobs, planned, finished)
	for _, job := range jobs[:2] {
		if got := results[job.index].scanned; !slices.Equal(got, []string{job.config, job.config}) {
			t.Errorf("program %d joined %v", job.index, got)
		}
	}
}
