package contracts

import (
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func findingsJSON(findings []*rule.Finding) string {
	items := make([]any, len(findings))
	for index, finding := range findings {
		items[index] = &finding.Object
	}
	return jskit.JSONStringify(items)
}

const usersV1 = `{
  "openapi": "3.0.3",
  "paths": {
    "/users/{id}": {
      "get": {
        "parameters": [{"name": "id", "in": "path", "schema": {"type": "string"}}],
        "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/User"}}}}}
      },
      "delete": {"responses": {"204": {"description": "gone"}}}
    }
  },
  "components": {"schemas": {"User": {"type": "object", "properties": {"id": {"type": "string"}, "age": {"type": "integer"}}}}}
}`

func TestCompareOpenApiReportsRemovedOperationAndField(t *testing.T) {
	usersV2 := strings.NewReplacer(
		`"delete": {"responses": {"204": {"description": "gone"}}}`, `"put": {"responses": {}}`,
		`"age": {"type": "integer"}`, `"age": {"type": "string"}`,
		"/users/{id}", "/users/{userId}",
		`"name": "id"`, `"name": "userId"`,
	).Replace(usersV1)
	findings, err := compareOpenApi(usersV1, usersV2, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"ruleId":"api-type-changed","side":"new","line":12,"column":105,"message":"Response field \"age\" of GET /users/{id} changed type from integer to string. Clients that parse it as integer break."},` +
		`{"ruleId":"api-removed-operation","side":"old","line":9,"column":17,"message":"Operation DELETE /users/{id} was removed. Clients that call it get 404 or 405."}]`
	if got := findingsJSON(findings); got != want {
		t.Fatalf("got %s", got)
	}
}

func TestCompareOpenApiMatchesHeadersCaseInsensitively(t *testing.T) {
	const original = `{"openapi":"3.0.3","paths":{"/orders":{"get":{"parameters":[
		{"in":"header","name":"X-Trace","required":true,"schema":{"type":"string","enum":["one","two"]}}
	],"responses":{"200":{"description":"ok"}}}}}}`
	renamed := strings.Replace(original, "X-Trace", "x-trace", 1)
	asQuery := func(document string) string { return strings.Replace(document, `"header"`, `"query"`, 1) }
	for _, change := range []struct{ before, after, wantRule string }{
		{original, renamed, ""},
		{original, strings.Replace(renamed, `,"two"`, "", 1), "api-enum-value-removed"},
		{original, strings.Replace(renamed, `"string","enum":["one","two"]`, `"integer"`, 1), "api-type-changed"},
		{asQuery(original), asQuery(renamed), "api-required-input"},
	} {
		findings, err := compareOpenApi(change.before, change.after, nil)
		if err != nil {
			t.Fatal(err)
		}
		if change.wantRule == "" && len(findings) == 0 {
			continue
		}
		if len(findings) != 1 || findings[0].RuleID() != change.wantRule || !strings.Contains(findings[0].String("message"), "x-trace") {
			t.Errorf("want rule %q, got %s", change.wantRule, findingsJSON(findings))
		}
	}
}

func TestCompareOpenApiIgnoresReservedHeaderParameters(t *testing.T) {
	const before = `{"openapi":"3.0.3","paths":{"/orders":{"get":{"parameters":[],"responses":{"200":{"description":"ok"}}}}}}`
	const parameters = `[
		{"in":"header","name":"Accept","required":true,"schema":{"type":"string"}},
		{"in":"header","name":"CONTENT-TYPE","required":true,"schema":{"type":"string"}},
		{"in":"header","name":"authorization","required":true,"schema":{"type":"string"}},
		{"in":"query","name":"Authorization","required":true,"schema":{"type":"string"}}
	]`
	after := strings.Replace(before, "[]", parameters, 1)
	findings, err := compareOpenApi(before, after, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].RuleID() != "api-required-input" ||
		!strings.Contains(findings[0].String("message"), `query parameter "Authorization"`) {
		t.Fatalf("expected only the required query parameter, got %s", findingsJSON(findings))
	}
}

func TestCompareOpenApiDistinguishesPathExtensionsFromWebhookNames(t *testing.T) {
	const before = `{"openapi":"3.1.0","paths":{
		"x-metadata":{"get":{"description":"metadata"}},
		"/x-metadata":{"get":{"responses":{"200":{"description":"ok"}}}}
	},"webhooks":{
		"constructor":{"post":{"responses":{"200":{"description":"ok"}}}},
		"x-metadata":{"post":{"responses":{"200":{"description":"ok"}}}},
		"toString":{"post":{"responses":{"200":{"description":"ok"}}}}
	}}`
	const after = `{"openapi":"3.1.0","paths":{},"webhooks":{
		"toString":{"post":{"responses":{"200":{"description":"ok"}}}}
	}}`
	findings, err := compareOpenApi(before, after, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Operation GET /x-metadata", "Webhook POST constructor", "Webhook POST x-metadata"}
	if len(findings) != len(want) {
		t.Fatalf("expected %v, got %s", want, findingsJSON(findings))
	}
	for index, prefix := range want {
		if findings[index].RuleID() != "api-removed-operation" || !strings.HasPrefix(findings[index].String("message"), prefix) {
			t.Errorf("expected %q, got %s", prefix, findingsJSON(findings))
		}
	}
}

func TestCompareOpenApiReadsReferencedFiles(t *testing.T) {
	entry := `{"openapi":"3.1.0","webhooks":{"userCreated":{"$ref":"hooks.json#/userCreated"}}}`
	options := &referenceOptions{entryFile: "api/openapi.json", readDocument: func(side string, file string) (string, bool) {
		switch {
		case file != "api/hooks.json":
			return "", false
		case side == "old":
			return `{"userCreated":{"post":{}}}`, true
		}
		return `{"userCreated":{}}`, true
	}}
	findings, err := compareOpenApi(entry, entry, options)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"ruleId":"api-removed-operation","side":"old","line":1,"column":24,"message":"Webhook POST userCreated was removed. Clients that rely on it stop receiving events.","file":"api/hooks.json"}]`
	if got := findingsJSON(findings); got != want {
		t.Fatalf("got %s", got)
	}
}

// The callback runs once, after both sides were read; only a false answer withholds the findings.
func TestCompareOpenApiWithholdsFindingsWhenReportFindingsIsFalse(t *testing.T) {
	entry := `{"openapi":"3.1.0","webhooks":{"userCreated":{"$ref":"hooks.json#/userCreated"}}}`
	for _, answer := range []any{false, true, nil} {
		calls := 0
		options := &referenceOptions{
			entryFile: "api/openapi.json",
			readDocument: func(side string, file string) (string, bool) {
				if side == "old" {
					return `{"userCreated":{"post":{}}}`, true
				}
				return `{"userCreated":{}}`, true
			},
			reportFindings: func() any {
				calls++
				return answer
			},
		}
		findings, err := compareOpenApi(entry, entry, options)
		if err != nil {
			t.Fatal(err)
		}
		if calls != 1 {
			t.Fatalf("reportFindings ran %d times", calls)
		}
		if withheld := answer == false; withheld != (len(findings) == 0) {
			t.Fatalf("answer %v: %d findings", answer, len(findings))
		}
	}
}

func TestCompareOpenApiRejectsNonDocuments(t *testing.T) {
	if _, err := compareOpenApi(`{"paths":{"/a":1}}`, `{}`, nil); err == nil {
		t.Fatal("a path that is not a Path Item must be refused")
	}
}

func TestEnumValueKeyIgnoresObjectKeyOrder(t *testing.T) {
	first, _ := parseDocument(`{"b":1,"a":[{"d":2,"c":3}],"10":0,"9":0}`)
	second, _ := parseDocument(`{"9":0,"a":[{"c":3,"d":2}],"b":1,"10":0}`)
	if enumValueKey(first) != enumValueKey(second) {
		t.Fatalf("%s != %s", enumValueKey(first), enumValueKey(second))
	}
	if got := enumValueKey(first); got != `{"9":0,"10":0,"a":[{"c":3,"d":2}],"b":1}` {
		t.Fatalf("got %s", got)
	}
}

func TestCompareGraphqlReportsBreakingChanges(t *testing.T) {
	oldSchema := "type Query {\n  user(id: ID!): User\n}\n\"\"\"A person\"\"\"\ntype User {\n  name: String!\n  role: Role\n}\nenum Role { ADMIN USER }\ninput Filter { q: String }\n"
	newSchema := "type Query {\n  user(id: ID!, tenant: ID!): User\n}\ntype User {\n  name: String\n}\nenum Role { USER }\ninput Filter { q: String, page: Int! }\n"
	findings, err := compareGraphql(oldSchema, newSchema)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"ruleId":"api-required-input","side":"new","line":2,"column":17,"message":"Argument Query.user(tenant) is new and non-null without a default. Clients that omit it get a validation error."},` +
		`{"ruleId":"api-type-changed","side":"new","line":5,"column":3,"message":"Field User.name changed from String! to String. Clients that rely on the old type break."},` +
		`{"ruleId":"api-removed-field","side":"old","line":7,"column":3,"message":"Field User.role was removed. Clients that select it get a validation error."},` +
		`{"ruleId":"api-enum-value-removed","side":"old","line":9,"column":13,"message":"Enum value Role.ADMIN was removed. Clients that send it, or that handle it in a response, break."},` +
		`{"ruleId":"api-required-input","side":"new","line":8,"column":27,"message":"Input field Filter.page is new and non-null without a default. Clients that omit it get a validation error."}]`
	if got := findingsJSON(findings); got != want {
		t.Fatalf("got %s", got)
	}
}

func TestTokenizeIgnoresCommentsOfCRLFFiles(t *testing.T) {
	tokens := tokenize("# note\r\ntype A { b: \U0001F600 }")
	if tokens[0].value != "type" {
		t.Fatalf("a comment before a CRLF is ignored: %q", tokens[0].value)
	}
	if last := tokens[len(tokens)-2]; last.column != 14 {
		t.Fatalf("the low surrogate token starts at column 14, got %d", last.column)
	}
	if _, err := parseSdl("query { a }"); err == nil || !strings.Contains(err.Error(), "is not a type-system definition") {
		t.Fatalf("got %v", err)
	}
}

// A 3.1 schema whose `$ref` target is `true` resolves to a new object of its siblings each time, so the reference
// back to it never meets a schema already seen. Node ends in a RangeError; a Go stack overflow would end the process.
func TestCompareOpenApiRefusesEndlessSchemas(t *testing.T) {
	for name, looped := range map[string]string{
		"items": `{"$ref":"#/components/schemas/Any","type":"array","items":{"$ref":"#/components/schemas/Looped"}}`,
		"allOf": `{"$ref":"#/components/schemas/Any","type":"object","allOf":[{"$ref":"#/components/schemas/Looped"}]}`,
	} {
		document := `{"openapi":"3.1.0","paths":{"/a":{"get":{"responses":{"200":{"content":{"application/json":{"schema":` +
			`{"$ref":"#/components/schemas/Looped"}}}}}}}},"components":{"schemas":{"Any":true,"Looped":` + looped + `}}}`
		if _, err := compareOpenApi(document, document, nil); err == nil || err.Error() != "Maximum call stack size exceeded" {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestParseSdlRefusesEndlessListTypes(t *testing.T) {
	if _, err := parseSdl("type A { b: " + strings.Repeat("[", 10_000)); err == nil || err.Error() != "Maximum call stack size exceeded" {
		t.Fatalf("got %v", err)
	}
}

func TestJSONLocatorCountsUTF16Columns(t *testing.T) {
	text := "{\n  \"\U0001F600é\": {\"a\": 1},\n  \"b\": [1, {\"c\": 2}]\n}"
	locate := newJSONLocator(text)
	for _, expected := range []struct {
		segments []string
		want     position
	}{
		{[]string{"\U0001F600é", "a"}, position{2, 16}},
		{[]string{"b", "1", "c"}, position{3, 18}},
		{[]string{"b", "9"}, position{3, 8}},
		{nil, position{1, 1}},
	} {
		if got := locate(expected.segments); got != expected.want {
			t.Errorf("%q: got %v, want %v", expected.segments, got, expected.want)
		}
	}
}

func BenchmarkJSONLocator(b *testing.B) {
	locate := newJSONLocator("[" + strings.Repeat("{\"name\": 1},\n", 100_000) + "1]")
	for b.Loop() {
		locate([]string{"99999", "name"})
	}
}

func TestCompareGraphqlReadsCRLFComments(t *testing.T) {
	oldSchema := "# users\ntype Query {\n  name: String # shown\n}\n"
	newSchema := "# users\ntype Query {\n  other: String\n}\n"
	want, err := compareGraphql(oldSchema, newSchema)
	if err != nil || len(want) == 0 {
		t.Fatalf("LF: %v %v", want, err)
	}
	crlf := func(schema string) string { return strings.ReplaceAll(schema, "\n", "\r\n") }
	got, err := compareGraphql(crlf(oldSchema), crlf(newSchema))
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("CRLF: %v %v, want %v", got, err, want)
	}
}

func TestCompareDtoLiteralUnionRoles(t *testing.T) {
	dto := func(status string) string {
		return "export class OrderDto { status: " + status + "; }"
	}
	tests := []struct {
		name      string
		before    string
		after     string
		roles     map[string]bool
		wantRules []string
	}{
		{
			name:      "output widening breaks clients",
			before:    "'a' | 'b'",
			after:     "'a' | 'b' | 'c'",
			roles:     map[string]bool{roleOutput: true},
			wantRules: []string{"api-type-changed"},
		},
		{
			name:      "output replacement breaks clients",
			before:    "'a'",
			after:     "'b'",
			roles:     map[string]bool{roleOutput: true},
			wantRules: []string{"api-type-changed"},
		},
		{
			name:      "output narrowing is safe",
			before:    "'a' | 'b'",
			after:     "'a'",
			roles:     map[string]bool{roleOutput: true},
			wantRules: nil,
		},
		{
			name:      "dual-role narrowing reports removed input value only",
			before:    "'a' | 'b'",
			after:     "'a'",
			roles:     map[string]bool{roleInput: true, roleOutput: true},
			wantRules: []string{"api-enum-value-removed"},
		},
		{
			name:      "dual-role widening reports output type change",
			before:    "'a' | 'b'",
			after:     "'a' | 'b' | 'c'",
			roles:     map[string]bool{roleInput: true, roleOutput: true},
			wantRules: []string{"api-type-changed"},
		},
		{
			name:      "input-only widening is safe",
			before:    "'a' | 'b'",
			after:     "'a' | 'b' | 'c'",
			roles:     map[string]bool{roleInput: true},
			wantRules: nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			findings, err := compareDto(dto(tc.before), dto(tc.after), "OrderDto", tc.roles, dtoOptions{file: "order.dto.ts"})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, finding := range findings {
				got = append(got, finding.RuleID())
			}
			if !reflect.DeepEqual(got, tc.wantRules) {
				t.Fatalf("got rules %v, want %v (%s)", got, tc.wantRules, findingsJSON(findings))
			}
		})
	}
}
