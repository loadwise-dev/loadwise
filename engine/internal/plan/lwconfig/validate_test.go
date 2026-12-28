package lwconfig

import (
	"slices"
	"testing"
)

func TestTrustedBindingWithAnUnknownKeyIsRejected(t *testing.T) {
	policy, err := parseJSON(`{"trustedBindings":[{"module":"a","export":"b","use":"c","extra":1},1]}`)
	if err != nil {
		t.Fatal(err)
	}
	problems := []string{}
	validateSecurityPolicy(policy, &problems)
	want := []string{
		"security.trustedBindings[0] must be an object with module, export and use.",
		"security.trustedBindings[1] must be an object with module, export and use.",
	}
	if !slices.Equal(problems, want) {
		t.Fatalf("problems = %q", problems)
	}
}
