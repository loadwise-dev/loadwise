package engine

import (
	"encoding/json"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func TestMaintScanMetadata(t *testing.T) {
	languages := jskit.NewMap[string, int]()
	languages.Set("TypeScript", 2)
	report := model.SourceScan{
		SourceCoverage: model.SourceCoverage{DiscoveredFiles: 5, ScannedFiles: 2, DependencyFiles: 2, PlacementFiles: 5, ResolvedInternalEdges: 1, LanguageCounts: languages},
		Findings:       []*rule.Finding{rule.NewFinding("a.ts", 1, 1, "example", "test")},
		SkippedFiles:   []model.SkippedFile{{File: "broken.ts", Reason: "1:5 unexpected token"}},
		SkippedRules:   []string{"unused-export"},
		PartialRules:   []string{"dependency-cycle"},
	}
	raw, err := maintScanMetadata(report)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{
		"mode": `"source"`, "discoveredFiles": "5", "scannedFiles": "2", "dependencyFiles": "2", "placementFiles": "5", "resolvedInternalEdges": "1",
		"languageCounts": `{"TypeScript":2}`, "skippedFiles": `[{"file":"broken.ts","reason":"1:5 unexpected token"}]`,
		"skippedRules": `["unused-export"]`, "partialRules": `["dependency-cycle"]`,
	}
	if len(got) != len(expected) {
		t.Fatalf("unexpected scan metadata: %s", raw)
	}
	for key, value := range expected {
		if string(got[key]) != value {
			t.Errorf("%s: got %s, want %s", key, got[key], value)
		}
	}
}
