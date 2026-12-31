package contracts

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	removableOpenAPI = `{"openapi":"3.0.0","paths":{"/a":{"get":{"responses":{}},"post":{"responses":{}}}}}`
	removableGraphql = "type Query { orders: [Order] }\ntype Order { id: ID! total: Int }\n"
)

// changesOf commits the files before, applies the working tree after ("" deletes a file) and returns `file rule`.
func changesOf(t *testing.T, before map[string]string, after map[string]string) []string {
	t.Helper()
	directory := committedProject(t, before)
	for name, text := range after {
		if text != "" {
			writeFiles(t, directory, map[string]string{name: text})
		} else if err := os.Remove(filepath.Join(directory, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
	}
	report, err := Check(directory, "HEAD", everyFile)
	if err != nil || report.Incomplete {
		t.Fatalf("incomplete comparison: %v %+v", err, report)
	}
	found := []string{}
	for _, finding := range report.Findings {
		found = append(found, finding.String("file")+" "+strings.TrimPrefix(finding.RuleID(), "api-"))
	}
	slices.Sort(found)
	return found
}

func TestDeletedContractFilesRemoveTheirContract(t *testing.T) {
	for _, test := range []struct {
		name          string
		before, after map[string]string
		want          []string
	}{
		{"deleted OpenAPI document", map[string]string{"api/openapi.json": removableOpenAPI}, map[string]string{"api/openapi.json": ""},
			[]string{"api/openapi.json removed-operation", "api/openapi.json removed-operation"}},
		{"deleted GraphQL schema", map[string]string{"schema.graphql": removableGraphql}, map[string]string{"schema.graphql": ""},
			[]string{"schema.graphql removed-field", "schema.graphql removed-field"}},
		{"renamed OpenAPI document that loses an operation", map[string]string{"openapi.json": removableOpenAPI},
			map[string]string{"openapi.json": "", "v1/openapi.yaml": "openapi: 3.0.0\npaths:\n  /a:\n    get:\n      responses: {}\n"},
			[]string{"openapi.json removed-operation"}},
		{"renamed GraphQL schema that loses a field and changes another", map[string]string{"old.graphql": removableGraphql},
			map[string]string{"old.graphql": "", "new.graphql": "type Query { orders: [Order!] }\ntype Order { id: ID }\n"},
			[]string{"new.graphql type-changed", "old.graphql removed-field"}},
		{"another document that was there before", map[string]string{"a/openapi.json": removableOpenAPI, "b/openapi.json": `{"openapi":"3.0.0","paths":{"/a":{"get":{}}}}`},
			map[string]string{"a/openapi.json": ""}, []string{"a/openapi.json removed-operation", "a/openapi.json removed-operation"}},
	} {
		if found := changesOf(t, test.before, test.after); !slices.Equal(found, test.want) {
			t.Errorf("%s: got %q, want %q", test.name, found, test.want)
		}
	}
}

func TestContractFilesThatMoveOrServeNoClientStayQuiet(t *testing.T) {
	for _, test := range []struct {
		name          string
		before, after map[string]string
	}{
		{"pure rename", map[string]string{"openapi.json": removableOpenAPI, "schema.graphql": removableGraphql},
			map[string]string{"openapi.json": "", "docs/orders-api.json": removableOpenAPI, "schema.graphql": "", "api/schema.gql": removableGraphql}},
		{"the same document in YAML", map[string]string{"openapi.json": removableOpenAPI},
			map[string]string{"openapi.json": "", "openapi.yaml": "openapi: 3.0.0\npaths:\n  /a:\n    get: {responses: {}}\n    post: {responses: {}}\n"}},
		{"one of two equal copies", map[string]string{"openapi.json": removableOpenAPI, "docs/openapi.json": removableOpenAPI}, map[string]string{"openapi.json": ""}},
		{"definitions moved to other files", map[string]string{"schema.graphql": removableGraphql, "base.graphql": "type Query { id: ID }"},
			map[string]string{"schema.graphql": "", "base.graphql": "type Query { id: ID orders: [Order] }", "order.graphql": "type Order { id: ID! total: Int }"}},
		{"client operations", map[string]string{"orders.graphql": "query Orders { orders { id } }"}, map[string]string{"orders.graphql": ""}},
		{"test fixture", map[string]string{"__fixtures__/openapi.json": removableOpenAPI, "test/schema.graphql": removableGraphql},
			map[string]string{"__fixtures__/openapi.json": "", "test/schema.graphql": ""}},
		{"generated from now on", map[string]string{"schema.graphql": removableGraphql}, map[string]string{"schema.graphql": "", ".gitignore": "schema.graphql\n"}},
	} {
		if found := changesOf(t, test.before, test.after); len(found) != 0 {
			t.Errorf("%s: unexpected findings %q", test.name, found)
		}
	}
}

func TestJSONContractWithAByteOrderMark(t *testing.T) {
	const mark = "\uFEFF"
	without := strings.Replace(removableOpenAPI, `,"post":{"responses":{}}`, "", 1)
	want := []string{"openapi.json removed-operation"}
	if found := changesOf(t, map[string]string{"openapi.json": mark + removableOpenAPI}, map[string]string{"openapi.json": mark + without}); !slices.Equal(found, want) {
		t.Errorf("got %q, want %q", found, want)
	}
	if found := changesOf(t, map[string]string{"openapi.json": mark + removableOpenAPI}, map[string]string{"openapi.json": removableOpenAPI}); len(found) != 0 {
		t.Errorf("dropping only the mark: unexpected findings %q", found)
	}
}
