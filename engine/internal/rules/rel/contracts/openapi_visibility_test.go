package contracts

import (
	"strings"
	"testing"
)

func TestOpenAPIPropertyVisibility(t *testing.T) {
	document := func(schema string) string {
		const content = `{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/Record"}}}}`
		return `{"openapi":"3.0.3","paths":{"/records":{"post":{"requestBody":` + content +
			`,"responses":{"200":` + content + `}}}},"components":{"schemas":{"Record":` + schema + `}}}`
	}
	const empty = `{"type":"object","properties":{}}`
	const colors = `{"type":"string","enum":["red","blue"]}`
	const red = `{"type":"string","enum":["red"]}`
	const visible = `{"type":"object","properties":{"id":{"type":"integer"}}}`
	const inputOnly = `{"type":"object","properties":{"id":{"type":"integer","writeOnly":true}}}`
	const outputOnly = `{"type":"object","properties":{"id":{"type":"integer","readOnly":true}}}`
	const optionalProfile = `{"properties":{"profile":{"type":"object","required":["id"],"properties":{"id":{"type":"integer"}}}}}`
	for _, sample := range []struct {
		name, before, after, rule, message string
	}{
		{"output-only type", outputOnly, strings.Replace(outputOnly, "integer", "string", 1), "api-type-changed", "Response field"},
		{"input-only type", inputOnly, strings.Replace(inputOnly, "integer", "string", 1), "api-type-changed", "Request field"},
		{"input-only removed", inputOnly, empty, "", ""},
		{"no longer returned", visible, inputOnly, "api-removed-field", "Response field"},
		{"output-only removed", outputOnly, empty, "api-removed-field", "Response field"},
		{"required when writable", outputOnly, `{"type":"object","required":["id"],"properties":{"id":{"type":"integer"}}}`, "api-required-input", "Request field"},
		{"optional profile becomes writable", strings.Replace(optionalProfile, `"type":"object"`, `"type":"object","readOnly":true`, 1), optionalProfile, "", ""},
		{"output-only enum", `{"properties":{"status":{"type":"string","readOnly":true,"enum":["a","b"]}}}`,
			`{"properties":{"status":{"type":"string","readOnly":true,"enum":["a"]}}}`, "", ""},
		{"input-only through allOf", `{"allOf":[` + visible + `,{"properties":{"id":{"writeOnly":true}}}]}`, empty, "", ""},
		{"input-only array", `{"properties":{"items":{"type":"array","writeOnly":true,"items":` + visible + `}}}`, empty, "", ""},
		{"root annotation", `{"writeOnly":true,"properties":{"id":{"type":"integer"}}}`, empty, "api-removed-field", "Response field"},
		{"root enum narrowed", colors, red, "api-enum-value-removed", "Request body"},
		{"root enum widened", red, colors, "", ""},
		{"root enum dropped", colors, `{"type":"string"}`, "", ""},
	} {
		t.Run(sample.name, func(t *testing.T) {
			findings, err := compareOpenApi(document(sample.before), document(sample.after), nil)
			if err != nil {
				t.Fatal(err)
			}
			if sample.rule == "" && len(findings) == 0 {
				return
			}
			if len(findings) != 1 || findings[0].RuleID() != sample.rule || !strings.Contains(findings[0].String("message"), sample.message) {
				t.Errorf("want %q for %q, got %s", sample.rule, sample.message, findingsJSON(findings))
			}
		})
	}
}
