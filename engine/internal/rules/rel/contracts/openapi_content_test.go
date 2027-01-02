package contracts

import "testing"

func TestSwaggerSingleBodySchemas(t *testing.T) {
	document := func(schema string) string {
		return `{"swagger":"2.0","paths":{"/orders":{"post":{"parameters":[{"name":"order","in":"body","schema":` +
			schema + `}],"responses":{"200":{"schema":` + schema + `}}}}}}`
	}
	before := document(`{"type":"object","properties":{"total":{"type":"number"}}}`)
	after := document(`{"type":"object","properties":{"state":{"type":"string"}},"required":["state"]}`)
	findings, err := compareOpenApi(before, after, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 2 || findings[0].RuleID() != "api-removed-field" || findings[1].RuleID() != "api-required-input" {
		t.Errorf("unexpected Swagger findings %s", findingsJSON(findings))
	}
}

func TestOpenAPIMediaTypesSharingSchema(t *testing.T) {
	const reference = `{"schema":{"$ref":"#/components/schemas/Order"}}`
	document := func(schema string) string {
		content := `{"content":{"application/json":` + reference + `,"application/xml":` + reference + `}}`
		return `{"openapi":"3.1.0","paths":{"/orders":{"post":{"requestBody":` + content +
			`,"responses":{"200":` + content + `}}}},"components":{"schemas":{"Order":` + schema + `}}}`
	}
	const before = `{"type":"object","properties":{"total":{"type":"number"},"state":{"type":"string","enum":["a","b"]}}}`
	const after = `{"type":"object","properties":{"state":{"type":"string","enum":["a"]}}}`
	findings, err := compareOpenApi(document(before), document(after), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 2 || findings[0].RuleID() != "api-removed-field" || findings[0].String("side") != "old" ||
		findings[1].RuleID() != "api-enum-value-removed" || findings[1].String("side") != "new" {
		t.Errorf("expected one response and one request finding, got %s", findingsJSON(findings))
	}
}

func TestOpenAPIMediaTypeCasing(t *testing.T) {
	document := func(variants string) string {
		return `{"openapi":"3.1.0","paths":{"/orders":{"get":{"responses":{"200":{"content":{
"application/json":{"schema":{"type":"object"}},
` + variants + `}}}}}}}`
	}
	const withField = `:{"schema":{"type":"object","properties":{
"total":{"type":"number"}}}}`
	const withoutField = `:{"schema":{"type":"object","properties":{}}}`
	const original = `"application/xml"` + withField
	const removed = `"Application/XML"` + withoutField
	findings, err := compareOpenApi(document(original), document(removed), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].RuleID() != "api-removed-field" || findings[0].Line() != 4 ||
		findings[0].String("side") != "old" {
		t.Errorf("expected the original XML field on line 4, got %s", findingsJSON(findings))
	}
	const changed = `"Application/XML":{"schema":{"type":"object","properties":{
"total":{"type":"string"}}}}`
	findings, err = compareOpenApi(document(original), document(changed), nil)
	if err != nil || len(findings) != 1 || findings[0].RuleID() != "api-type-changed" ||
		findings[0].String("side") != "new" || findings[0].Line() != 4 {
		t.Errorf("expected the updated XML field on line 4, got %s, error %v", findingsJSON(findings), err)
	}
	for _, sample := range []struct{ name, before, after string }{
		{"unchanged", original, `"Application/XML"` + withField},
		{"different parameters", `"application/xml; profile=A"` + withField, `"Application/XML; profile=a"` + withoutField},
		{"ambiguous old", original + `, "Application/XML"` + withField, removed},
		{"ambiguous new", original, removed + `, "application/xml"` + withoutField},
	} {
		t.Run(sample.name, func(t *testing.T) {
			findings, err := compareOpenApi(document(sample.before), document(sample.after), nil)
			if err != nil || len(findings) != 0 {
				t.Fatalf("unexpected findings %s, error %v", findingsJSON(findings), err)
			}
		})
	}
}

func TestOpenAPIMatchingMediaTypes(t *testing.T) {
	const primary = `"application/json":{"schema":{"type":"object"}}`
	const vendor = `"application/vnd.orders+json":{"schema":`
	const total = `{"type":"object","properties":{"total":{"type":"number"}}}`
	const empty = `{"type":"object","properties":{}}`
	const required = `{"type":"object","properties":{"total":{"type":"number"}},"required":["total"]}`
	const wide = `{"type":"string","enum":["red","blue"]}`
	const narrow = `{"type":"string","enum":["red"]}`
	const jsonTotal = `"application/json":{"schema":` + total + "}"
	const xmlEmpty = `"application/xml":{"schema":` + empty + "}"
	const xmlTotal = `"application/xml":{"schema":` + total + "}"
	const xmlRequired = `"application/xml":{"schema":` + required + "}"
	paired := func(schema string) string {
		return primary + "," + vendor + schema + "}"
	}
	document := func(content string, request bool) string {
		body := `{"content":{` + content + `}}`
		operation := `"responses":{"200":` + body + `}`
		if request {
			operation = `"requestBody":` + body + `,"responses":{}`
		}
		return `{"openapi":"3.1.0","paths":{"/orders":{"post":{` + operation + `}}}}`
	}
	for _, sample := range []struct {
		name                         string
		request                      bool
		before, after, rule, message string
	}{
		{"second response field", false, paired(total), paired(empty), "api-removed-field", `"total"`},
		{"second response type", false, paired(wide), paired(total), "api-type-changed", "Response body"},
		{"second required input", true, paired(total), paired(required), "api-required-input", `"total"`},
		{"second input mixed case", true, primary + `,"application/xml":{"schema":` + total + "}", primary + `,"Application/XML":{"schema":` + required + "}", "api-required-input", `"total"`},
		{"second input enum", true, paired(wide), paired(narrow), "api-enum-value-removed", "blue"},
		{"missing primary schema", false, `"application/json":{},` + vendor + total + "}", `"application/json":{},` + vendor + empty + "}", "api-removed-field", `"total"`},
		{"old single input", true, vendor + wide + "}", paired(narrow), "api-enum-value-removed", "blue"},
		{"wildcard fallback", false, `"application/*":{"schema":` + total + "}", primary, "api-removed-field", `"total"`},
		{"unchanged reorder", true, paired(total), vendor + total + "}," + primary, "", ""},
		{"new preferred response", false, vendor + total + "}", paired(total), "", ""},
		{"additional required variant", true, primary, paired(required), "", ""},
		{"removed secondary response", false, paired(total), primary, "", ""},
		{"removed preferred response first", false, jsonTotal + "," + xmlEmpty, xmlEmpty, "", ""},
		{"removed preferred response last", false, xmlEmpty + "," + jsonTotal, xmlEmpty, "", ""},
		{"removed preferred request first", true, primary + "," + xmlRequired, xmlRequired, "", ""},
		{"removed preferred request last", true, xmlRequired + "," + primary, xmlRequired, "", ""},
		{"remaining XML loses field", false, xmlTotal + "," + jsonTotal, xmlEmpty, "api-removed-field", `"total"`},
		{"remaining XML requires field", true, primary + "," + xmlTotal, xmlRequired, "api-required-input", `"total"`},
		{"widened enum", true, paired(narrow), paired(wide), "", ""},
	} {
		t.Run(sample.name, func(t *testing.T) {
			before, after := document(sample.before, sample.request), document(sample.after, sample.request)
			if sample.rule != "" {
				expectOneFinding(t, sample.name, before, after, sample.rule, sample.message)
				return
			}
			if findings, err := compareOpenApi(before, after, nil); err != nil || len(findings) != 0 {
				t.Fatalf("unexpected findings %s, error %v", findingsJSON(findings), err)
			}
		})
	}
}
