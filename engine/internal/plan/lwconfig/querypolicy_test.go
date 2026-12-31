package lwconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

func TestSourcePolicyUsesLoadedPerformanceSettings(t *testing.T) {
	root := t.TempDir()
	filename := filepath.Join(root, "loadwise.config.json")
	load := func(contents string) *Settings {
		t.Helper()
		if err := os.WriteFile(filename, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		settings, err := Load(root, &filename)
		if err != nil {
			t.Fatal(err)
		}
		return settings
	}
	original := load(`{"performance":{"parallelReads":[{"from":"@app/reads","exports":["fetchUser","fetchPosts"]}]}}`)
	changed := load(`{"performance":{"parallelReads":false}}`)
	policy, err := SourcePolicy(SourcePolicyInput{Settings: original, Directory: root})
	if err != nil || !strings.Contains(jskit.JSONStringify(policy), "fetchPosts") {
		t.Fatalf("lost the loaded performance policy: %v", err)
	}
	if _, err := SourcePolicy(SourcePolicyInput{Settings: changed, Directory: root}); err == nil || !strings.Contains(err.Error(), filename) {
		t.Fatalf("expected the invalid policy to name its config, got %v", err)
	}
}

// The rule builds its index from the groups, so a policy that drops them silences it.
func TestQueryPolicyKeepsParallelReadGroups(t *testing.T) {
	const text = `{"parallelReads":[{"from":"@app/reads","exports":["fetchUser","fetchPosts"]}]}`
	policy, err := parseJSON(text)
	if err != nil {
		t.Fatal(err)
	}
	validated, err := ValidateQueryPolicy(policy)
	if err != nil {
		t.Fatal(err)
	}
	if got := jskit.JSONStringify(validated); got != text {
		t.Errorf("got %s", got)
	}
}
