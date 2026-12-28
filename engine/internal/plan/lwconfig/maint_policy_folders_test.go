package lwconfig

import (
	"encoding/json"
	"strings"
	"testing"
)

func policyOf(t *testing.T, section string) (*MaintPolicy, error) {
	t.Helper()
	config, err := parseJSON(section)
	if err != nil {
		t.Fatal(err)
	}
	return PolicyFromConfig(config)
}

func TestConfigFoldersAcceptATrailingSlash(t *testing.T) {
	policy, err := policyOf(t, `{"exclude":["generated/"],"boundaries":[{"from":"src/domain/","disallow":["src/http/"]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal([]any{policy.Exclude, policy.Boundaries})
	if err != nil {
		t.Fatal(err)
	}
	if want := `[["generated"],[{"from":"src/domain","disallow":["src/http"]}]]`; string(encoded) != want {
		t.Errorf("policy = %s, want %s", encoded, want)
	}
	if _, err := policyOf(t, `{"exclude":["/"]}`); err == nil || !strings.Contains(err.Error(), "project-relative") {
		t.Errorf("the root folder: %v", err)
	}
}

func TestMaintainabilityLimitsAreConfigurableAndValidated(t *testing.T) {
	policy, err := policyOf(t, `{"limits":{"longParameterCount":3}}`)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := policy.Limits.Get("longParameterCount"); got != float64(3) {
		t.Errorf("longParameterCount = %v", got)
	}
	for section, want := range map[string]string{
		`{"limits":{"longParameterCount":0}}`: "positive integer",
		`{"limits":{"unknown":3}}`:            "Allowed keys",
	} {
		if _, err := policyOf(t, section); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", section, err, want)
		}
	}
}
