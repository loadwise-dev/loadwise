package source

import "testing"

func TestFilterExistenceFixRequiresInlinePredicate(t *testing.T) {
	for _, test := range []struct{ text, want string }{
		{"values.filter(Boolean).length > 0", "no fix"},
		{"values.filter((Boolean)).length === 0", "no fix"},
		{"values.filter(value => value).length > 0", "values.some(value => value)"},
	} {
		input := inputAt(t, "/example.ts", test.text, "filter")
		if got := applied(input, filterExistenceFix(input)); got != test.want {
			t.Errorf("%s: got %q, want %q", test.text, got, test.want)
		}
	}
}
