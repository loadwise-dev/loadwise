package evidencefrontendseo

import (
	"fmt"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

func TestInspectTracesRedisDatabaseIndexTypes(t *testing.T) {
	const traceID = "eb1cb651c7564c96a743b9304d229afe"
	span := func(id int, indexType, database string) string {
		return fmt.Sprintf(`{
			"spanID":"%016x","references":[{"refType":"CHILD_OF","traceID":"%s","spanID":"0200000000000000"}],
			"tags":[{"key":"db.system","type":"string","value":"redis"},
				{"key":"db.statement","type":"string","value":"GET key"},
				{"key":"net.peer.name","type":"string","value":"host"},
				{"key":"db.redis.database_index","type":"%s","value":"%s"}]
		}`, id, traceID, indexType, database)
	}
	inspect := func(second string) *TraceInspection {
		t.Helper()
		text := fmt.Sprintf(`{"traceID":"%s","spans":[%s,%s]}`, traceID, span(1, "string", "0"), second)
		doc, err := jskit.JSONParse(text)
		if err != nil {
			t.Fatal(err)
		}
		result, err := InspectTraces(doc, 2)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if result := inspect(span(2, "string", "1")); len(result.Findings) != 0 {
		t.Errorf("different Redis databases shared a group: %+v", result)
	}
	if result := inspect(span(2, "int64", "0")); len(result.Findings) != 1 || result.Findings[0].RuleID() != "duplicate-key-read" {
		t.Errorf("same Redis database did not share a group: %+v", result)
	}
}

func TestInspectTracesJaegerServiceTags(t *testing.T) {
	processes, err := jskit.JSONParse(`{
		"tagged":{"tags":[{"key":"service.name","type":"string","value":"worker"}]},
		"named":{"serviceName":"api","tags":[{"key":"service.name","type":"string","value":"worker"}]}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	for processID, expected := range map[string]string{"tagged": "worker", "named": "api"} {
		tags, err := jaegerResourceTags(processes, processID)
		if err != nil || len(tags) != 1 {
			t.Fatalf("expected one service tag for %s, got %v, %v", processID, tags, err)
		}
		if service, ok := tagStringValue(tags[0]); !ok || service != expected {
			t.Errorf("process %s has service %q, want %q", processID, service, expected)
		}
	}
}

func TestInspectTracesJaegerErrorFlags(t *testing.T) {
	for _, failed := range []bool{true, false} {
		if jaegerError(makeTag("error", "boolValue", failed)) != failed ||
			jaegerError(makeTag("error", "stringValue", fmt.Sprint(failed))) != failed {
			t.Errorf("Jaeger error=%t should agree for boolean and string tags", failed)
		}
	}
}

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

func inspectText(t *testing.T, text string) (*TraceInspection, error) {
	t.Helper()
	document, err := jskit.JSONParse(text)
	if err != nil {
		t.Fatal(err)
	}
	return InspectTraces(document, 5)
}

// A processID that is an array names no process; it used to panic as an unhashable map key.
func TestInspectTracesWithArrayGroupKeys(t *testing.T) {
	jaeger := `{"data": [{"traceID": "eb1cb651c7564c96a743b9304d229afe", "spans": [{"spanID": "0000000000000001", "processID": [1]}]}]}`
	if inspection, err := inspectText(t, jaeger); err != nil || inspection.ScannedSpans != 1 {
		t.Errorf("Jaeger: %+v, %v", inspection, err)
	}
	zipkin := `[{"traceId": "eb1cb651c7564c96a743b9304d229afe", "id": "0000000000000001", "localEndpoint": {"serviceName": []}}]`
	if _, err := inspectText(t, zipkin); err == nil || err.Error() != "Invalid Zipkin service name." {
		t.Errorf("Zipkin: %v", err)
	}
}

func TestInspectTracesReportsTheFirstTraceError(t *testing.T) {
	duplicateAttribute := `{"traceID": "eb1cb651c7564c96a743b9304d229afe", "spans": [{"spanID": "0000000000000001", "tags": [` +
		`{"key": "a", "type": "string", "value": ""}, {"key": "a", "type": "string", "value": ""}]}]}`
	_, err := inspectText(t, `{"data": [`+duplicateAttribute+`, {"traceID": "bad"}]}`)
	if err == nil || err.Error() != "Duplicate OTLP attribute at span.attributes." {
		t.Errorf("got %v", err)
	}
}
