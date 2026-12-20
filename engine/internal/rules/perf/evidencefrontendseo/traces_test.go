package evidencefrontendseo

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

func TestInspectTracesOTLPAndLegacy(t *testing.T) {
	otlp := `{
		"resourceSpans": [{
			"resource": {"attributes": [{"key": "service.name", "value": {"stringValue": "api"}}]},
			"scopeSpans": [{
				"spans": [
					{"traceId": "eb1cb651c7564c96a743b9304d229afe", "spanId": "0000000000000001", "parentSpanId": "0200000000000000", "kind": 3, "attributes": [{"key": "db.system.name", "value": {"stringValue": "postgresql"}}, {"key": "db.query.text", "value": {"stringValue": "SELECT id FROM users WHERE id = $1"}}]},
					{"traceId": "eb1cb651c7564c96a743b9304d229afe", "spanId": "0000000000000002", "parentSpanId": "0200000000000000", "kind": 3, "attributes": [{"key": "db.system.name", "value": {"stringValue": "postgresql"}}, {"key": "db.query.text", "value": {"stringValue": "SELECT id FROM users WHERE id = $1"}}]}
				]
			}]
		}]
	}`
	doc, err := jskit.JSONParse(otlp)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	res, err := InspectTraces(doc, 2)
	if err != nil {
		t.Fatalf("InspectTraces failed: %v", err)
	}
	if res.ScannedSpans != 2 || res.EligibleDbSpans != 2 || len(res.Findings) != 1 {
		t.Fatalf("unexpected result: scanned=%d eligible=%d findings=%d", res.ScannedSpans, res.EligibleDbSpans, len(res.Findings))
	}
	if res.Findings[0].RuleID() != "repeated-db-span" {
		t.Fatalf("expected repeated-db-span, got %s", res.Findings[0].RuleID())
	}

	zipkin := `[{"traceId": "eb1cb651c7564c96a743b9304d229afe", "id": "0000000000000001", "parentId": null, "localEndpoint": null, "tags": {"db.system": "redis", "db.statement": "KEYS user:*"}}]`
	zDoc, err := jskit.JSONParse(zipkin)
	if err != nil {
		t.Fatalf("parse zipkin failed: %v", err)
	}
	zRes, err := InspectTraces(zDoc, 5)
	if err != nil {
		t.Fatalf("InspectTraces zipkin failed: %v", err)
	}
	if len(zRes.Findings) != 1 || zRes.Findings[0].RuleID() != "redis-keys-scan" {
		t.Fatalf("expected 1 redis-keys-scan finding, got %d", len(zRes.Findings))
	}

	if _, err := InspectTraces(doc, 1); err == nil {
		t.Fatal("expected threshold < 2 error")
	}
}
