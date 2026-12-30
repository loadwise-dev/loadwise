package contracts

import (
	"strings"
	"testing"
)

func TestCompareGraphqlRootOperations(t *testing.T) {
	const custom = "schema { query: Root } "
	const types = "type Root { orders: [ID!]! } type Query { status: String } "
	const old = custom + types
	const implicit = "type Query { status: String, order: ID }"
	for _, sample := range []struct {
		name, before, after, rule, member string
	}{
		{"non-root Query", old, custom + "type Root { orders: [ID!]! } type Query { name: String }", "api-removed-field", "Query.status"},
		{"custom query", old, custom + "type Root { name: String } type Query { status: String }", "api-removed-operation", "Root.orders"},
		{"reassigned query", old, "schema { query: Query } " + types, "api-removed-operation", "Root.orders"},
		{"implicit query replaced", implicit + " type Root { order: ID }", custom + implicit + " type Root { order: ID }", "api-removed-operation", "Query.status"},
		{"reassigned with same field", old, "schema { query: Next } " + types + "type Next { orders: [ID!]! }", "", ""},
		{"new root requires input", old, "schema { query: Next } " + types + "type Next { orders(limit: Int!): [ID!]! }", "api-required-input", "orders(limit)"},
		{"removed mutation mapping", "schema { query: Root, mutation: Write } " + types + "type Write { submit: ID }",
			old + "type Write { submit: ID }", "api-removed-operation", "Write.submit"},
		{"schema extension preserves implicit query", "extend schema @link(url: \"local\") " + implicit, "type Query { status: String }", "api-removed-operation", "Query.order"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			findings, err := compareGraphql(sample.before, sample.after)
			if err != nil {
				t.Fatal(err)
			}
			if sample.rule == "" && len(findings) == 0 {
				return
			}
			if len(findings) != 1 || findings[0].RuleID() != sample.rule || !strings.Contains(findings[0].String("message"), sample.member) {
				t.Errorf("want %q for %q, got %s", sample.rule, sample.member, findingsJSON(findings))
			}
		})
	}
}
