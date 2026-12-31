package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func evidencePlanJSON(t *testing.T, input string) string {
	t.Helper()
	inspection, err := inspectEvidencePlan([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	result, err := json.Marshal(inspection)
	if err != nil {
		t.Fatal(err)
	}
	return string(result)
}

func TestEvidencePlanEmptyResults(t *testing.T) {
	for input, want := range map[string]string{
		"\uFEFF" + `[{"Plan":{"Node Type":"Index Scan","Actual Rows":1,"Actual Loops":1}}]`:            `{"engine":"postgresql","findings":[]}`,
		`{"executionStats":{"nReturned":1,"totalDocsExamined":1,"executionStages":{"stage":"FETCH"}}}`: `{"engine":"mongodb","findings":[]}`,
	} {
		if result := evidencePlanJSON(t, input); result != want {
			t.Errorf("got %s, want %s", result, want)
		}
	}
}

func TestEvidencePlanFindingMetrics(t *testing.T) {
	for input, prefix := range map[string]string{
		`{"Plan":{"Node Type":"Seq Scan","Actual Rows":2,"Actual Loops":5,"Rows Removed by Filter":198,"Filter":"private_filter"}}`:                                      `{"engine":"postgresql","findings":[{"ruleId":"pg-sequential-scan","node":"Seq Scan","path":"Plan","examined":1000,"returned":10,"loops":5,"message":"`,
		`{"executionStats":{"nReturned":1,"totalDocsExamined":1500,"executionStages":{"stage":"COLLSCAN","docsExamined":1500,"nReturned":1,"filter":"private_filter"}}}`: `{"engine":"mongodb","findings":[{"ruleId":"mongo-collection-scan","node":"COLLSCAN","path":"executionStats.executionStages","examined":1500,"returned":1,"message":"`,
	} {
		result := evidencePlanJSON(t, input)
		if !strings.HasPrefix(result, prefix) || strings.Contains(result, "private_filter") {
			t.Errorf("unexpected plan report %s", result)
		}
	}
}

func TestEvidencePlanErrors(t *testing.T) {
	for input, want := range map[string]string{
		`{"Plan":`:                      "Plan file contains invalid JSON.",
		`{} {}`:                         "Plan file contains invalid JSON.",
		`{"Plan":{"Node Type":"Sort"}}`: "Expected a nonnegative numeric execution statistic for Actual Loops (EXPLAIN ANALYZE required).",
		`{"queryPlanner":{}}`:           "MongoDB executionStats with executed stages is required.",
	} {
		result, err := inspectEvidencePlan([]byte(input))
		if result != nil || err == nil || err.Error() != want {
			t.Errorf("got %v (%v), want error %q", result, err, want)
		}
	}
}
