package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func traceReportJSON(t *testing.T, input []byte, threshold int) string {
	t.Helper()
	inspection, err := inspectEvidenceTraces(input, threshold)
	if err != nil {
		t.Fatal(err)
	}
	report, err := json.Marshal(inspection)
	if err != nil {
		t.Fatal(err)
	}
	return string(report)
}

func TestEvidenceTracesErrors(t *testing.T) {
	for _, test := range []struct {
		input     string
		threshold int
		want      string
	}{
		{`{"private":`, 5, "Trace file contains invalid JSON."},
		{`{} {}`, 5, "Trace file contains invalid JSON."},
		{`{}`, 1, "Trace threshold must be an integer of at least 2."},
		{`null`, 5, "Expected an OTLP, Jaeger, or Zipkin trace export."},
		{`{"resourceSpans":[false]}`, 5, "Expected an OTLP array of objects at resourceSpans."},
	} {
		report, err := inspectEvidenceTraces([]byte(test.input), test.threshold)
		if report != nil || err == nil || err.Error() != test.want {
			t.Errorf("got %v (%v), want %q", report, err, test.want)
		}
	}
}

func TestEvidenceTracesMetadata(t *testing.T) {
	for input, want := range map[string]string{
		"\uFEFF" + `{"resourceSpans":[]}`: `{"scannedSpans":0,"eligibleDbSpans":0,"findings":[]}`,
		`{"data":[{"traceID":"eb1cb651c7564c96a743b9304d229afe","spans":[{"spanID":"0000000000000001"}]}]}`: `{"scannedSpans":1,"eligibleDbSpans":0,"findings":[]}`,
	} {
		if report := traceReportJSON(t, []byte(input), 5); report != want {
			t.Errorf("got %s, want %s", report, want)
		}
	}
}

const repeatedSpan = `"traceId":"eb1cb651c7564c96a743b9304d229afe","parentId":"0200000000000000","kind":"CLIENT","tags":{"db.system":"postgresql","db.statement":"SELECT id FROM private_table WHERE id = $1"}`
const repeatedTrace = `[{"id":"0000000000000001","timestamp":1000,"duration":2000,` + repeatedSpan +
	`},{"id":"0000000000000002","timestamp":3000,"duration":4000,` + repeatedSpan + `}]`

func TestEvidenceTracesThresholdAndImpact(t *testing.T) {
	input := []byte(repeatedTrace)
	const metadata = `{"scannedSpans":2,"eligibleDbSpans":2,"findings":[`
	if quiet := traceReportJSON(t, input, 3); quiet != metadata+`]}` {
		t.Fatalf("unexpected report below threshold: %s", quiet)
	}
	report := traceReportJSON(t, input, 2)
	const prefix = metadata + `{"ruleId":"repeated-db-span","traceId":"eb1cb651c7564c96a743b9304d229afe","parentSpanId":"0200000000000000","exampleSpanId":"0000000000000001","system":"postgresql","count":2,"message":"`
	const impact = `"impact":{"kind":"estimated","measured":["before"],"before":6,"after":4,"unit":"ms","method":"`
	if !strings.HasPrefix(report, prefix) || !strings.Contains(report, impact) || strings.Contains(report, "private_table") {
		t.Errorf("unexpected report at threshold: %s", report)
	}
}
