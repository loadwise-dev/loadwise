package requestnode2

import "testing"

func TestGraphQLLiteralMemberSource(t *testing.T) {
	for _, test := range []struct {
		properties, key, expected string
	}{
		{"id: first, id: second", "id", "second"},
		{"id: first, ...rest", "id", ""},
		{"...rest, id: last", "id", "last"},
		{"id: first, [key]: other", "id", ""},
		{"id: first, get id() { return second }", "id", ""},
		{"id: first, id", "id", "id"},
		{"'': empty, id: other", "", "empty"},
		{"'i\\u0064': escaped", "id", "escaped"},
		{"1: numeric", "1", "numeric"},
	} {
		literal := ormReadExpression("({" + test.properties + "})").Expression()
		got := literalMemberSource(literal, test.key)
		if got == nil && test.expected == "" {
			continue
		}
		if got == nil || got.Text() != test.expected {
			t.Errorf("unexpected member source for %q in {%s}", test.key, test.properties)
		}
	}
}
