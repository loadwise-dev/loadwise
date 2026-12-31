package contracts

import (
	"strings"
	"testing"
)

func expectOneFinding(t *testing.T, name string, before string, after string, ruleID string, message string) {
	t.Helper()
	findings, err := compareOpenApi(before, after, nil)
	if err != nil {
		t.Errorf("%s: %v", name, err)
		return
	}
	if len(findings) != 1 || findings[0].RuleID() != ruleID || !strings.Contains(findings[0].String("message"), message) {
		t.Errorf("%s: want %s with %q, got %s", name, ruleID, message, findingsJSON(findings))
	}
}

func TestOpenAPI32IsReadLike31(t *testing.T) {
	const operation = `{"responses":{"200":{"content":{"application/json":{"schema":{"type":"string"}}}}}}`
	document := func(section string, methods string) string {
		return `{"openapi":"3.2.0","` + section + `":{"/a":{` + methods + `}}}`
	}
	expectOneFinding(t, "webhook", document("webhooks", `"post":`+operation), document("webhooks", ""), "api-removed-operation", "Webhook POST")
	expectOneFinding(t, "query method", document("paths", `"query":`+operation), document("paths", ""), "api-removed-operation", "QUERY /a")
	expectOneFinding(t, "trace method", document("paths", `"trace":`+operation), document("paths", ""), "api-removed-operation", "TRACE /a")
}

func TestAdditionalOperationsOfOpenAPI32(t *testing.T) {
	const operation = `{"responses":{"200":{"content":{"application/json":{"schema":{"type":"object","properties":{"id":{"type":"string"}}}}}}}}`
	document := func(version string, item string) string {
		return `{"openapi":"` + version + `","paths":{"/a":{"get":{"responses":{}},` + item + `}}}`
	}
	copies := document("3.2.0", `"additionalOperations":{"COPY":`+operation+`}`)
	expectOneFinding(t, "removed", copies, document("3.2.0", `"additionalOperations":{}`), "api-removed-operation", "Operation COPY /a was removed")
	expectOneFinding(t, "changed", copies, strings.Replace(copies, `"id"`, `"key"`, 1), "api-removed-field", "COPY /a")
	for name, test := range map[string]struct{ before, after string }{
		"added":               {document("3.2.0", `"summary":"a"`), copies},
		"the fixed field":     {document("3.2.0", `"additionalOperations":{"QUERY":`+operation+`}`), document("3.2.0", `"query":`+operation)},
		"unknown to 3.1":      {document("3.1.0", `"additionalOperations":{"COPY":`+operation+`}`), document("3.1.0", `"summary":"a"`)},
		"no operation object": {document("3.2.0", `"additionalOperations":{"COPY":true}`), document("3.2.0", `"summary":"a"`)},
	} {
		if findings, err := compareOpenApi(test.before, test.after, nil); err != nil || len(findings) != 0 {
			t.Errorf("%s: %v %s", name, err, findingsJSON(findings))
		}
	}
}

func TestArrayItemsNoLongerAcceptAValue(t *testing.T) {
	const wide, narrow = `{"type":"array","items":{"$ref":"#/components/schemas/Wide"}}`, `{"type":"array","items":{"enum":["a"]}}`
	document := func(operation string, schema string) string {
		return `{"openapi":"3.0.0","components":{"schemas":{"Wide":{"enum":["a","b"]}}},"paths":{"/a":{"post":` +
			strings.Replace(operation, "SCHEMA", schema, 1) + `}}}`
	}
	for name, test := range map[string]struct{ operation, message string }{
		"parameter": {`{"parameters":[{"name":"status","in":"query","schema":SCHEMA}]}`, `query parameter "status" of POST /a no longer accepts "b" in its list`},
		"field":     {`{"requestBody":{"content":{"application/json":{"schema":{"type":"object","properties":{"tags":SCHEMA}}}}}}`, `Request field "tags[]" of POST /a no longer accepts "b"`},
		"body":      {`{"requestBody":{"content":{"application/json":{"schema":SCHEMA}}}}`, `Request body of POST /a no longer accepts "b" in its list`},
	} {
		expectOneFinding(t, name, document(test.operation, wide), document(test.operation, narrow), "api-enum-value-removed", test.message)
		if findings, err := compareOpenApi(document(test.operation, narrow), document(test.operation, wide), nil); err != nil || len(findings) != 0 {
			t.Errorf("%s widened: %v %s", name, err, findingsJSON(findings))
		}
	}
	response := `{"responses":{"200":{"content":{"application/json":{"schema":{"type":"object","properties":{"tags":SCHEMA}}}}}}}`
	if findings, err := compareOpenApi(document(response, wide), document(response, narrow), nil); err != nil || len(findings) != 0 {
		t.Errorf("a response may list fewer values: %v %s", err, findingsJSON(findings))
	}
}
