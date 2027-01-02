package main

import (
	"encoding/json"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func catalogEvidence(t *testing.T, document string) []*rule.Finding {
	t.Helper()
	result, err := inspectEvidence(nil, json.RawMessage(`{"operation":"catalog","document":`+document+`}`))
	if err != nil {
		t.Fatal(err)
	}
	findings, ok := result.([]*rule.Finding)
	if !ok || findings == nil {
		t.Fatalf("expected a finding array, got %#v", result)
	}
	return findings
}

func TestEvidenceCatalogEmpty(t *testing.T) {
	for _, engine := range []string{"postgres", "mysql"} {
		findings := catalogEvidence(t, `{"engine":"`+engine+`","tables":{}}`)
		if len(findings) != 0 {
			t.Fatalf("%s empty catalog returned %d findings", engine, len(findings))
		}
	}
}

func TestEvidenceCatalogPostgresKeepsOrder(t *testing.T) {
	findings := catalogEvidence(t, `{"engine":"postgres","statsAgeDays":7,"tables":{
		"shop.z":{"schema":"shop","name":"z","indexes":[{"name":"z_idx","scans":0}]},
		"shop.a":{"schema":"shop","name":"a","indexes":[{"name":"a_idx","scans":0}]}
	}}`)
	if len(findings) != 2 || findings[0].String("target") != "shop.z" || findings[1].String("target") != "shop.a" {
		t.Fatalf("expected findings in catalog order, got %v", findings)
	}
	if reason := findings[0].String("contextualReason"); reason != "" {
		t.Fatalf("unexpected suppression after seven days: %s", reason)
	}
}

func TestEvidenceCatalogMysqlUsesUptime(t *testing.T) {
	findings := catalogEvidence(t, `{"engine":"mysql","uptimeDays":1,
		"tables":{"shop.items":{"schema":"shop","name":"items","indexes":[{"name":"region_idx","usable":true}]}},
		"unusedIndexes":[{"schema_name":"shop","table_name":"items","index_name":"region_idx"}]
	}`)
	if len(findings) != 1 || findings[0].String("contextualReason") != "The server has run for 1 day, less than 7 days; weekly or monthly jobs may still use this index." {
		t.Fatalf("expected one contextual index finding, got %v", findings)
	}
}

func TestEvidenceCatalogMysqlRequiresVisibleIndex(t *testing.T) {
	for _, visibility := range []string{"", `,"usable":false`} {
		findings := catalogEvidence(t, `{"engine":"mysql","uptimeDays":1,
			"tables":{"shop.items":{"schema":"shop","name":"items","indexes":[{"name":"region_idx"`+visibility+`}]}},
			"unusedIndexes":[{"schema_name":"shop","table_name":"items","index_name":"region_idx"}]
		}`)
		if len(findings) != 0 {
			t.Errorf("unexpected index finding with visibility %q: %v", visibility, findings)
		}
	}
}

func TestEvidenceCatalogRejectsInvalidInput(t *testing.T) {
	for _, document := range []string{`{}`, `{"engine":"other","tables":{}}`} {
		if _, err := inspectEvidence(nil, json.RawMessage(`{"operation":"catalog","document":`+document+`}`)); err == nil {
			t.Fatalf("accepted invalid catalog %s", document)
		}
	}
}
