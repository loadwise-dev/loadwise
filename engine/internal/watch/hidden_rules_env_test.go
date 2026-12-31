package watch

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// A scan of the watch runs hidden rules only when the watch itself was told to.
func TestAScanInheritsTheHiddenRuleOverride(t *testing.T) {
	const variable = "LOADWISE_INTERNAL_RUN_HIDDEN_RULES"
	inherited := func() []string {
		environment := session{}.command(Options{Engine: "engine"}).Env
		return slices.DeleteFunc(environment, func(entry string) bool { return !strings.HasPrefix(entry, variable+"=") })
	}
	t.Setenv(variable, "1")
	if got := inherited(); !slices.Equal(got, []string{variable + "=1"}) {
		t.Errorf("set: %v", got)
	}
	// Setenv above restores the variable after the test.
	if err := os.Unsetenv(variable); err != nil {
		t.Fatal(err)
	}
	if got := inherited(); len(got) > 0 {
		t.Errorf("unset: %v", got)
	}
}
